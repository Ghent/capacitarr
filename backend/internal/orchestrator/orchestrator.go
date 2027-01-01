// Package orchestrator is the product loop: given fetched, enriched media and
// a disk group, it scores, filters, expands collections, and dispatches by
// mode. It does not own the poll timer, fetch, or cycle finalize.
//
// engine.Evaluate stays pure — this type is the I/O-adjacent dispatcher that
// sits between scoring and queues. Dependencies are small interfaces, not
// *services.Registry.
package orchestrator

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/engine"
	"capacitarr/internal/events"
	"capacitarr/internal/integrations"
	"capacitarr/internal/services"
)

// Approval is the approval-queue surface used during a disk-group evaluation.
// Satisfied by *services.ApprovalService.
type Approval interface {
	ClearQueueForDiskGroup(diskGroupID uint) (int, error)
	ListSnoozedKeys(diskGroupID uint) (map[string]bool, error)
	BulkUpsertPending(items []db.ApprovalQueueItem) (created int, updated int, err error)
	ReconcileQueue(diskGroupID uint, neededKeys map[string]bool) (int, error)
}

// Deletion is the live / dry-run enqueue surface used by dispatchByMode.
// Satisfied by *services.DeletionService.
type Deletion interface {
	QueueFromEngine(req services.EngineDeleteRequest) error
}

// IntegrationConfigs looks up per-integration flags (collection deletion,
// import exclusion). Satisfied by *services.IntegrationService.
type IntegrationConfigs interface {
	GetByID(id uint) (*db.IntegrationConfig, error)
}

// Sunset is the sunset-queue surface used by the sunset dispatch arm and
// post-admit escalate. Satisfied by *services.SunsetService.
type Sunset interface {
	ListSunsettedKeys(diskGroupID uint) (held map[string]db.SunsetQueueItem, saved map[string]bool, err error)
	BulkQueueSunset(items []db.SunsetQueueItem, deps services.SunsetDeps) (int, error)
	Review(diskGroupID uint, check services.SunsetCheck, deps services.SunsetDeps) (services.SunsetReview, error)
	Escalate(diskGroupID uint, targetBytes int64, deps services.SunsetDeps) (services.SunsetRelease, error)
}

// Publisher is the event-bus surface for ThresholdBreached / EngineError /
// SunsetMisconfigured. Satisfied by *events.EventBus.
type Publisher interface {
	Publish(event events.Event)
}

// Deps is the narrow constructor surface. Poller wires concrete services
// once; the disk group and per-cycle registry are arguments, not lookups.
type Deps struct {
	Approval     Approval
	Deletion     Deletion
	Integrations IntegrationConfigs
	Sunset       Sunset
	Bus          Publisher
	// SunsetDeps is the label/escalation handoff bag already used by
	// SunsetService. Registry is filled per evaluation from the fetch
	// result — do not set it here.
	SunsetDeps services.SunsetDeps
}

// Orchestrator is the named product loop: threshold → score → filter →
// expand collections → dispatch by mode (auto / approval / dry-run / sunset).
type Orchestrator struct {
	approval     Approval
	deletion     Deletion
	integrations IntegrationConfigs
	sunset       Sunset
	bus          Publisher
	sunsetDeps   services.SunsetDeps
}

// New constructs an Orchestrator from injected interfaces.
func New(deps Deps) *Orchestrator {
	return &Orchestrator{
		approval:     deps.Approval,
		deletion:     deps.Deletion,
		integrations: deps.Integrations,
		sunset:       deps.Sunset,
		bus:          deps.Bus,
		sunsetDeps:   deps.SunsetDeps,
	}
}

func (o *Orchestrator) sunsetDepsFor(ectx *evaluationContext) services.SunsetDeps {
	deps := o.sunsetDeps
	deps.Registry = ectx.registry
	deps.RunStatsID = ectx.runStatsID
	return deps
}

// processItem groups a media item with its evaluation metadata for dispatch.
// Used by expandCollections and dispatchByMode to carry context through the pipeline.
type processItem struct {
	item            integrations.MediaItem
	diskGroupID     uint // The group the item is on, which can differ within a collection
	score           float64
	factors         []engine.ScoreFactor
	collectionGroup string // non-empty if part of a collection
}

// evaluationContext bundles the state of evaluating one disk group.
type evaluationContext struct {
	group      db.DiskGroup
	acc        *RunAccumulator
	groupAcc   *GroupAccumulator
	disks      Disks
	allItems   []integrations.MediaItem
	registry   *integrations.IntegrationRegistry
	runStatsID uint
	prefs      db.PreferenceSet
	weights    map[string]int
	rules      []db.CustomRule
	evalCtx    *engine.EvaluationContext

	// Lazy-initialized caches shared across sub-functions.
	snoozedKeys            map[string]bool               // Also has the items that sunset mode saved
	holds                  map[string]db.SunsetQueueItem // Items on the countdown, by db.ItemKey
	collections            map[collectionKey]*collection
	libraryItems           map[string]integrations.MediaItem // Use library()
	integrationConfigCache map[uint]*db.IntegrationConfig
	otherGroups            map[uint]bool // Result of mayDeleteFrom, by disk group ID

	// Set when QueueFromEngine hits the in-memory cap. dispatchFiltered
	// stops sending more items for this disk group.
	queueFull bool
	// escalating is set while items are deleted without a countdown, because the
	// disk is critically full.
	escalating bool
	// skipSunsetAdmit is set when ListSunsettedKeys fails. New holds are
	// skipped; escalate still runs. Step 3 also skips (held set unknown).
	skipSunsetAdmit bool
	// scoredCandidates holds every item that may be deleted, in the order in which they
	// should go. It is not cut to the space needed, because some will be skipped.
	scoredCandidates []engine.EvaluatedItem
}

// library returns allItems by db.ItemKey.
func (ectx *evaluationContext) library() map[string]integrations.MediaItem {
	if ectx.libraryItems == nil {
		ectx.libraryItems = make(map[string]integrations.MediaItem, len(ectx.allItems))
		for _, item := range ectx.allItems {
			ectx.libraryItems[db.ItemKey(item.IntegrationID, item.ExternalID)] = item
		}
	}
	return ectx.libraryItems
}

// EvaluateDiskGroup scores all media items on a disk group and, when the
// disk is above evaluateAt, admits candidates through the shared pipeline
// (score → filter → expand → dispatchByMode). Returns the number of items
// handed to the executor this cycle (live / dry-run jobs, plus sunset
// escalate releases). The acc accumulator collects per-run metrics across
// multiple disk group evaluations. disks holds every disk in this run, so that
// an item counts toward one group only. Call SettleApprovals after the last group.
func (o *Orchestrator) EvaluateDiskGroup(acc *RunAccumulator, group db.DiskGroup, disks Disks, allItems []integrations.MediaItem, registry *integrations.IntegrationRegistry, runStatsID uint, prefs db.PreferenceSet, weights map[string]int, rules []db.CustomRule, evalCtx *engine.EvaluationContext) int {
	effectiveTotal := group.EffectiveTotalBytes()
	if effectiveTotal == 0 {
		slog.Warn("Disk group effective total is 0, skipping evaluation",
			"component", "poller", "mount", group.MountPath,
			"totalBytes", group.TotalBytes, "override", group.TotalBytesOverride)
		return 0
	}
	currentPct := float64(group.UsedBytes) / float64(effectiveTotal) * 100

	// Get or create a per-group accumulator and record disk usage info.
	groupAcc := acc.GetOrCreate(group.ID, group.DiskID().String(), group.Mode)
	groupAcc.DiskUsagePct = currentPct
	groupAcc.DiskThreshold = group.ThresholdPct
	groupAcc.DiskTargetPct = group.TargetPct

	if group.Paused() {
		groupAcc.PauseReason = services.PauseReason(group)
		slog.Warn("Skipping a disk group, because its cleanup is paused",
			"component", "poller", "mount", group.MountPath, "diskGroupID", group.ID,
			"awaitingDiskChoice", group.AwaitingDiskChoice, "stuckDeletions", len(group.StuckDeletions), "recycleBins", len(group.RecycleBins), "missingData", len(group.MissingData))
		return 0
	}

	policy := PolicyFor(group)
	if !policy.OK {
		groupAcc.FailReason = failedWithoutThreshold
		slog.Warn("Sunset mode skipped — sunset threshold not configured",
			"component", "poller", "mount", group.MountPath, "diskGroupID", group.ID)
		o.bus.Publish(events.SunsetMisconfiguredEvent{
			DiskGroupID: group.ID,
			MountPath:   group.DiskID().String(),
		})
		return 0
	}

	// Build the shared evaluation context for sub-functions.
	ectx := &evaluationContext{
		group:                  group,
		acc:                    acc,
		groupAcc:               groupAcc,
		disks:                  disks,
		allItems:               withoutShowsThatHaveSeasons(allItems),
		registry:               registry,
		runStatsID:             runStatsID,
		prefs:                  prefs,
		weights:                weights,
		rules:                  rules,
		evalCtx:                evalCtx,
		collections:            make(map[collectionKey]*collection),
		integrationConfigCache: make(map[uint]*db.IntegrationConfig),
		otherGroups:            make(map[uint]bool),
		snoozedKeys:            make(map[string]bool),
		holds:                  make(map[string]db.SunsetQueueItem),
	}

	// Look after the holds first. Their countdown is a promise, so this does not
	// depend on how full the disk is.
	var review services.SunsetReview
	if group.Mode == db.ModeSunset {
		var ok bool
		if review, ok = o.reviewSunset(ectx, allItems); !ok {
			groupAcc.FailReason = failedOnError
			return 0
		}
	}

	if !policy.ShouldEvaluate(currentPct) {
		slog.Debug("Disk within evaluateAt, no action needed", "component", "poller",
			"mount", group.MountPath, "usedPct", fmt.Sprintf("%.1f", currentPct),
			"evaluateAt", policy.EvaluateAt, "mode", group.Mode)

		// Below evaluateAt: approval clears engine-queued holds. Sunset
		// keeps existing holds (household promise). Dry-run / auto no-op.
		if group.Mode != db.ModeSunset {
			plan := acc.approvalsOf(group.ID)
			plan.evaluated, plan.belowThreshold = true, true
		}

		return review.Queued
	}

	groupAcc.CleanupNeeded = true
	slog.Info("Disk evaluateAt breached, evaluating media", "component", "poller",
		"mount", group.MountPath, "currentPct", fmt.Sprintf("%.1f", currentPct),
		"evaluateAt", policy.EvaluateAt, "mode", group.Mode)

	if group.Mode != db.ModeSunset {
		o.bus.Publish(events.ThresholdBreachedEvent{
			MountPath:    group.DiskID().String(),
			CurrentPct:   currentPct,
			ThresholdPct: group.ThresholdPct,
			TargetPct:    group.TargetPct,
		})
	}

	if group.Mode == db.ModeSunset {
		if !o.loadSunsettedKeys(ectx, group) {
			ectx.skipSunsetAdmit = true
			groupAcc.FailReason = failedOnError
		}
	} else if !o.loadSnoozedKeys(ectx, group) {
		groupAcc.FailReason = failedOnError
		return 0
	}

	// Score the candidates, then hand them on until the byte budget is used (action
	// budget for dry-run/approval/auto, hold budget for sunset).
	targetBytesToFree := o.scoreCandidates(ectx, currentPct, effectiveTotal, policy.BudgetFromPct())
	escalate := policy.ShouldEscalate(currentPct)

	deletionsQueued := review.Queued
	if group.Mode == db.ModeSunset {
		targetBytesToFree -= waitingBytes(ectx)
	}
	if targetBytesToFree > 0 && !ectx.skipSunsetAdmit {
		filtered, skipped := filterCandidates(ectx.scoredCandidates, ectx.snoozedKeys)
		queued, freed := o.dispatchFiltered(ectx, filtered, &skipped, targetBytesToFree)
		deletionsQueued += queued
		if !escalate { // An escalation has a target of its own
			o.reportShortfall(ectx, targetBytesToFree-freed, skipped)
		}
	}

	// Duration-hold escalate: after Admit, free down to target (not
	// evaluateAt). Steps 1–2 release holds; step 3 live-admits unheld
	// candidates from the same score → filter → expand set.
	if escalate {
		slog.Warn("Sunset escalation triggered — disk exceeds critical",
			"component", "poller", "mount", group.MountPath,
			"currentPct", fmt.Sprintf("%.1f", currentPct),
			"criticalPct", policy.EscalateAt,
			"targetPct", policy.Target)

		targetBytes := policy.ActionBudgetBytes(currentPct, effectiveTotal) - review.Freed
		if targetBytes <= 0 {
			return deletionsQueued // The expired items free enough
		}
		sunsetDeps := o.sunsetDepsFor(ectx)
		sunsetDeps.Keep = review.Keep
		release, err := o.sunset.Escalate(group.ID, targetBytes, sunsetDeps)
		if err != nil {
			// Without the group's holds, step 3 could delete unheld items while
			// expired ones wait. Leave the group alone until the next run.
			slog.Error("Sunset escalation failed, skipping it for this run", "component", "poller",
				"mount", group.MountPath, "error", err)
			o.bus.Publish(events.EngineErrorEvent{
				Error: fmt.Sprintf("sunset escalation failed for %s: %v", group.DiskID(), err),
			})
			groupAcc.FailReason = failedOnError
			return deletionsQueued
		}
		groupAcc.FreedBytes += release.Freed

		missing := targetBytes - release.Freed
		var liveQueued int
		var skipped skipStats
		// Nothing else goes for the items that could not be queued. The next run tries
		// them again.
		if remaining := missing - release.FailedBytes; remaining > 0 && !ectx.skipSunsetAdmit {
			var liveFreed int64
			liveQueued, liveFreed, skipped = o.dispatchSunsetEscalateLive(ectx, remaining)
			missing -= liveFreed
		}
		skipped.failed += release.Failed
		o.reportShortfall(ectx, missing, skipped)
		return deletionsQueued + release.Queued + liveQueued
	}

	return deletionsQueued
}

// loadSnoozedKeys loads the snoozed items of a disk group. It fails closed: a lookup
// error must not queue deletions that the user has snoozed.
func (o *Orchestrator) loadSnoozedKeys(ectx *evaluationContext, group db.DiskGroup) bool {
	keys, err := o.approval.ListSnoozedKeys(group.ID)
	if err != nil {
		slog.Error("Failed to load snoozed keys, not deleting from the disk group",
			"component", "poller", "mount", group.MountPath, "error", err)
		o.bus.Publish(events.EngineErrorEvent{
			Error: fmt.Sprintf("failed to load snoozed keys for %s: %v", group.DiskID(), err),
		})
		return false
	}
	maps.Copy(ectx.snoozedKeys, keys)
	return true
}

// loadSunsettedKeys loads the items of a disk group that already have a sunset hold.
// Without them, an item could get a second one. Items that were saved are not deleted
// anymore, so they are skipped like snoozed ones.
func (o *Orchestrator) loadSunsettedKeys(ectx *evaluationContext, group db.DiskGroup) bool {
	held, saved, err := o.sunset.ListSunsettedKeys(group.ID)
	if err != nil {
		slog.Error("Failed to load sunsetted keys, skipping new sunset queueing",
			"component", "poller", "mount", group.MountPath, "error", err)
		return false
	}
	maps.Copy(ectx.holds, held)
	maps.Copy(ectx.snoozedKeys, saved)
	return true
}

// waitingBytes returns the size of the items on the countdown that will be deleted at
// its end. They are still on the disk, so if they did not count, each run would add more
// until the whole library is on the countdown. Their place on the list does not matter,
// because the countdown is a promise. Snoozed and protected items do not count.
//
// Call it after scoreCandidates, and before anything is added to the countdown.
func waitingBytes(ectx *evaluationContext) int64 {
	var bytes int64
	for _, ev := range ectx.scoredCandidates {
		key := db.ItemKey(ev.Item.IntegrationID, ev.Item.ExternalID)
		if _, held := ectx.holds[key]; held && !ectx.snoozedKeys[key] {
			bytes += ev.Item.SizeBytes
		}
	}
	// An item that could not be loaded is not on the list, but waits too.
	for key, hold := range ectx.holds {
		_, loaded := ectx.library()[key]
		if !loaded && ectx.disks.Unloaded[hold.IntegrationID] && !ectx.snoozedKeys[key] {
			bytes += hold.SizeBytes
		}
	}
	return bytes
}

// reviewSunset checks the holds of a disk group against the current library, and
// queues those whose countdown is over. It returns false if the group must be left
// alone in this run.
func (o *Orchestrator) reviewSunset(ectx *evaluationContext, allItems []integrations.MediaItem) (services.SunsetReview, bool) {
	if !o.loadSnoozedKeys(ectx, ectx.group) {
		return services.SunsetReview{}, false
	}
	// The user can hold a whole show, so shows with seasons are needed here.
	items := itemsOnDisk(ectx, allItems)
	evaluated := engine.NewEvaluator().Evaluate(items, ectx.weights, ectx.rules, ectx.prefs.TiebreakerMethod, ectx.evalCtx)
	review, err := o.sunset.Review(ectx.group.ID, services.SunsetCheck{
		Items:    evaluated.Items,
		Snoozed:  ectx.snoozedKeys,
		Complete: ectx.evalCtx == nil || len(ectx.evalCtx.BrokenIntegrationTypes) == 0,
	}, o.sunsetDepsFor(ectx))
	if err != nil {
		slog.Error("Failed to check the sunset items, skipping the disk group for this run",
			"component", "poller", "mount", ectx.group.MountPath, "error", err)
		o.bus.Publish(events.EngineErrorEvent{
			Error: fmt.Sprintf("failed to check sunset items for %s: %v", ectx.group.DiskID(), err),
		})
		return services.SunsetReview{}, false
	}
	ectx.groupAcc.FreedBytes += review.Freed
	ectx.groupAcc.SunsetSaved += review.Saved
	return review, true
}

func itemsOnDisk(ectx *evaluationContext, items []integrations.MediaItem) []integrations.MediaItem {
	var onDisk []integrations.MediaItem
	for _, item := range items {
		if disk, ok := ectx.disks.Layout.DiskOf(item.IntegrationID, item.Path); ok && disk == ectx.group.DiskID() {
			onDisk = append(onDisk, item)
		}
	}
	return onDisk
}

// withoutShowsThatHaveSeasons removes each show that also has season items, so that
// only its seasons can be deleted. If the user wants whole shows, the caller has
// already removed the seasons.
//
// This must happen before anything is scored or selected. Otherwise, a show can be
// selected without its seasons and nothing would stop it from being deleted, even
// if its seasons are protected.
func withoutShowsThatHaveSeasons(items []integrations.MediaItem) []integrations.MediaItem {
	hasSeasons := make(map[string]bool)
	for _, item := range items {
		if item.Type == integrations.MediaTypeSeason {
			hasSeasons[db.ItemKey(item.IntegrationID, item.ShowExternalID)] = true
		}
	}
	kept := make([]integrations.MediaItem, 0, len(items))
	for _, item := range items {
		if item.Type != integrations.MediaTypeShow || !hasSeasons[db.ItemKey(item.IntegrationID, item.ExternalID)] {
			kept = append(kept, item)
		}
	}
	return kept
}

// scoreCandidates filters items to the mount path, runs engine evaluation, and stores
// the result in scoredCandidates. budgetFromPct is the preset binding (targetPct for
// action budget, sunsetPct for hold budget). Returns the target bytes to free.
func (o *Orchestrator) scoreCandidates(ectx *evaluationContext, currentPct float64, effectiveTotal int64, budgetFromPct float64) int64 {
	// Filter items on this mount
	normalizedMount := normalizePath(ectx.group.MountPath)
	diskItems := itemsOnDisk(ectx, ectx.allItems)

	if len(diskItems) == 0 {
		slog.Warn("No items matched disk mount path — approval queue cannot be populated",
			"component", "poller", "mount", ectx.group.MountPath,
			"normalizedMount", normalizedMount, "totalItems", len(ectx.allItems))
		if len(ectx.allItems) > 0 {
			sampleCount := 3
			if len(ectx.allItems) < sampleCount {
				sampleCount = len(ectx.allItems)
			}
			for i := 0; i < sampleCount; i++ {
				slog.Debug("Sample item path for mount mismatch diagnosis",
					"component", "poller", "itemPath", normalizePath(ectx.allItems[i].Path),
					"mount", normalizedMount)
			}
		}
	}
	slog.Debug("Items on disk mount", "component", "poller",
		"mount", ectx.group.MountPath, "itemCount", len(diskItems))

	// Use the extracted Evaluator for scoring + categorization
	evaluator := engine.NewEvaluator()
	evalResult := evaluator.Evaluate(diskItems, ectx.weights, ectx.rules, ectx.prefs.TiebreakerMethod, ectx.evalCtx)
	ectx.groupAcc.Evaluated += int64(evalResult.TotalCount)
	ectx.groupAcc.Protected += int64(len(evalResult.Protected))

	slog.Debug("Evaluation summary", "component", "poller",
		"mount", ectx.group.MountPath,
		"evaluated", evalResult.TotalCount,
		"protected", len(evalResult.Protected),
		"candidates", len(evalResult.Candidates))

	ectx.scoredCandidates = evalResult.Candidates

	targetBytesToFree := int64((currentPct - budgetFromPct) / 100.0 * float64(effectiveTotal))
	if targetBytesToFree <= 0 {
		slog.Warn("Target bytes to free is zero or negative, skipping evaluation",
			"component", "poller", "mount", ectx.group.MountPath,
			"currentPct", fmt.Sprintf("%.1f", currentPct),
			"budgetFromPct", budgetFromPct,
			"targetBytesToFree", targetBytesToFree)
		return 0
	}

	slog.Info("Candidate selection for approval/deletion", "component", "poller",
		"mount", ectx.group.MountPath,
		"mode", ectx.group.Mode,
		"totalCandidates", len(evalResult.Candidates),
		"targetBytesToFree", targetBytesToFree)

	return targetBytesToFree
}

// skipStats tracks how many candidates were skipped for each reason.
type skipStats struct {
	zeroScore  int
	snoozed    int
	collection int // In a collection that must be kept
	failed     int // Could not be handed on because of an error
}

// filterCandidates applies snooze-skip and zero-score removal. Returns the
// filtered list and skip statistics.
func filterCandidates(candidates []engine.EvaluatedItem, snoozedKeys map[string]bool) ([]engine.EvaluatedItem, skipStats) {
	var stats skipStats

	filtered := make([]engine.EvaluatedItem, 0, len(candidates))
	for _, ev := range candidates {
		if ev.IsProtected || ev.Score <= 0 {
			stats.zeroScore++
			continue
		}

		// Skip snoozed items.
		snoozedKey := db.ItemKey(ev.Item.IntegrationID, ev.Item.ExternalID)
		if snoozedKeys[snoozedKey] {
			stats.snoozed++
			slog.Debug("Skipping snoozed item", "component", "poller", "media", ev.Item.Title)
			continue
		}

		filtered = append(filtered, ev)
	}

	return filtered, stats
}

// dispatchByMode routes a single processItem through the appropriate execution
// mode (auto, approval, dry-run, sunset). Returns (deletionsQueued, bytesFreed).
// If the item could not be handed on, both are 0.
func (o *Orchestrator) dispatchByMode(ectx *evaluationContext, pi processItem, pendingBatch *[]db.ApprovalQueueItem, sunsetBatch *[]db.SunsetQueueItem) (int, int64) {
	switch ectx.group.Mode {
	case db.ModeAuto:
		deleter, err := ectx.registry.Deleter(pi.item.IntegrationID)
		if err != nil {
			slog.Error("Integration not registered as MediaDeleter", "component", "poller",
				"integrationId", pi.item.IntegrationID, "error", err)
			return 0, 0
		}

		addImportExclusion, err := o.addImportExclusion(ectx, pi)
		if err != nil {
			return 0, 0
		}

		if err := o.deletion.QueueFromEngine(services.EngineDeleteRequest{
			Client:             deleter,
			Item:               pi.item,
			Score:              pi.score,
			Factors:            pi.factors,
			RunStatsID:         ectx.runStatsID,
			DiskGroupID:        pi.diskGroupID,
			CollectionGroup:    pi.collectionGroup,
			AddImportExclusion: addImportExclusion,
		}); err != nil {
			if errors.Is(err, services.ErrDeletionQueueFull) {
				ectx.queueFull = true
				ectx.groupAcc.QueueFullSkipped++
			}
			return 0, 0
		}
		ectx.groupAcc.Candidates++
		ectx.groupAcc.FreedBytes += pi.item.SizeBytes
		return 1, pi.item.SizeBytes

	case db.ModeApproval:
		factorsJSON, marshalErr := json.Marshal(pi.factors)
		if marshalErr != nil {
			slog.Error("Failed to marshal score factors", "component", "poller", "error", marshalErr)
			factorsJSON = []byte("[]")
		}
		diskGroupID := pi.diskGroupID
		*pendingBatch = append(*pendingBatch, db.ApprovalQueueItem{
			MediaName:       pi.item.Title,
			MediaType:       string(pi.item.Type),
			ScoreDetails:    string(factorsJSON),
			SizeBytes:       pi.item.SizeBytes,
			Score:           pi.score,
			PosterURL:       pi.item.PosterURL,
			IntegrationID:   pi.item.IntegrationID,
			ExternalID:      pi.item.ExternalID,
			DiskGroupID:     &diskGroupID,
			Trigger:         db.TriggerEngine,
			CollectionGroup: pi.collectionGroup,
		})

		ectx.acc.approvalsOf(pi.diskGroupID).needed[db.ItemKey(pi.item.IntegrationID, pi.item.ExternalID)] = true
		ectx.groupAcc.Candidates++
		ectx.groupAcc.FreedBytes += pi.item.SizeBytes

		slog.Info("Engine action taken", "component", "poller",
			"media", pi.item.Title, "action", "queued_for_approval", "score", pi.score, "freed", pi.item.SizeBytes,
			"collectionGroup", pi.collectionGroup)
		return 0, pi.item.SizeBytes

	case db.ModeSunset:
		factorsJSON, marshalErr := json.Marshal(pi.factors)
		if marshalErr != nil {
			slog.Error("Failed to marshal sunset candidate factors", "component", "poller",
				"mediaName", pi.item.Title, "error", marshalErr)
			return 0, 0
		}
		tmdbID := pi.item.TMDbID
		*sunsetBatch = append(*sunsetBatch, db.SunsetQueueItem{
			MediaName:       pi.item.Title,
			MediaType:       string(pi.item.Type),
			TmdbID:          &tmdbID,
			IntegrationID:   pi.item.IntegrationID,
			ExternalID:      pi.item.ExternalID,
			SizeBytes:       pi.item.SizeBytes,
			Score:           pi.score,
			ScoreDetails:    string(factorsJSON),
			PosterURL:       pi.item.PosterURL,
			DiskGroupID:     pi.diskGroupID,
			CollectionGroup: pi.collectionGroup,
			Trigger:         db.TriggerEngine,
			DeletionDate:    time.Now().UTC().AddDate(0, 0, ectx.prefs.SunsetDays),
		})
		ectx.groupAcc.Candidates++

		slog.Info("Engine action taken", "component", "poller",
			"media", pi.item.Title, "action", "queued_for_sunset", "score", pi.score,
			"collectionGroup", pi.collectionGroup)
		return 0, pi.item.SizeBytes

	default:
		// Dry-run mode
		if err := o.deletion.QueueFromEngine(services.EngineDeleteRequest{
			Client:          nil,
			Item:            pi.item,
			Score:           pi.score,
			Factors:         pi.factors,
			RunStatsID:      ectx.runStatsID,
			DiskGroupID:     pi.diskGroupID,
			CollectionGroup: pi.collectionGroup,
			ForceDryRun:     true,
		}); err != nil {
			if errors.Is(err, services.ErrDeletionQueueFull) {
				ectx.queueFull = true
				ectx.groupAcc.QueueFullSkipped++
			}
			return 0, 0
		}
		ectx.groupAcc.Candidates++
		ectx.groupAcc.FreedBytes += pi.item.SizeBytes

		slog.Info("Engine action taken", "component", "poller",
			"media", pi.item.Title, "action", db.ActionDryDelete, "score", pi.score, "freed", pi.item.SizeBytes,
			"collectionGroup", pi.collectionGroup)
		return 1, pi.item.SizeBytes
	}
}

// flushSunsetBatch writes the sunset Admit batch. No-op when empty.
func (o *Orchestrator) flushSunsetBatch(ectx *evaluationContext, sunsetBatch []db.SunsetQueueItem) {
	if len(sunsetBatch) == 0 {
		return
	}
	created, err := o.sunset.BulkQueueSunset(sunsetBatch, o.sunsetDepsFor(ectx))
	if err != nil {
		ectx.groupAcc.FailReason = failedOnError
		slog.Error("Failed to queue sunset items", "component", "poller",
			"mount", ectx.group.MountPath, "error", err)
		return
	}
	for _, item := range sunsetBatch {
		ectx.holds[db.ItemKey(item.IntegrationID, item.ExternalID)] = item
	}
	ectx.groupAcc.SunsetQueued += created
	slog.Info("Sunset items queued", "component", "poller",
		"mount", ectx.group.MountPath, "count", created)
}

// flushPendingBatch writes the approval batch. No-op when empty.
func (o *Orchestrator) flushPendingBatch(ectx *evaluationContext, pendingBatch []db.ApprovalQueueItem) {
	if len(pendingBatch) == 0 {
		return
	}
	created, updated, err := o.approval.BulkUpsertPending(pendingBatch)
	if err != nil {
		ectx.groupAcc.FailReason = failedOnError
		slog.Error("Failed to batch upsert approval queue items", "component", "poller",
			"mount", ectx.group.MountPath, "batchSize", len(pendingBatch), "error", err)
		o.bus.Publish(events.EngineErrorEvent{
			Error: fmt.Sprintf("failed to save %d approval items for %s: %v", len(pendingBatch), ectx.group.DiskID(), err),
		})
		return
	}
	slog.Info("Batch upserted approval queue items", "component", "poller",
		"mount", ectx.group.MountPath, "created", created, "updated", updated)
}

// SettleApprovals removes the approval items that this run did not select again. Call
// it once, after every disk group was evaluated, because a collection can add items to
// the queue of another group.
func (o *Orchestrator) SettleApprovals(acc *RunAccumulator) {
	for groupID, plan := range acc.approvals {
		if !plan.evaluated {
			continue
		}
		var err error
		if plan.belowThreshold && len(plan.needed) == 0 {
			_, err = o.approval.ClearQueueForDiskGroup(groupID)
		} else {
			_, err = o.approval.ReconcileQueue(groupID, plan.needed)
		}
		if err != nil {
			slog.Error("Failed to remove outdated approval items", "component", "poller",
				"diskGroupID", groupID, "error", err)
		}
	}
}

// dispatchFiltered hands on candidates until their sizes add up to the space needed. It
// returns the number of deletions queued and the bytes that the selected items free. In
// sunset mode, the space needed must not include the items on the countdown anymore
// (waitingBytes).
//
// Skipped items do not count, so others go instead. Items that failed do count: the next
// run tries them again, and dry-run must select the same items as the other modes.
func (o *Orchestrator) dispatchFiltered(ectx *evaluationContext, filtered []engine.EvaluatedItem, skipped *skipStats, targetBytesToFree int64) (int, int64) {
	var bytesSelected, bytesFreed int64
	var deletionsQueued int
	var pendingBatch []db.ApprovalQueueItem
	var sunsetBatch []db.SunsetQueueItem

	for i, ev := range filtered {
		if bytesSelected >= targetBytesToFree {
			break
		}
		if ectx.queueFull {
			remaining := countNeeded(filtered[i:], targetBytesToFree-bytesSelected)
			ectx.groupAcc.QueueFullSkipped += remaining
			slog.Warn("Deletion queue full — pausing further dispatch for this disk group",
				"component", "poller", "mount", ectx.group.MountPath,
				"skipped", remaining, "queueFullSkipped", ectx.groupAcc.QueueFullSkipped)
			break
		}

		slog.Debug("Deletion candidate", "component", "poller",
			"media", ev.Item.Title, "score", fmt.Sprintf("%.4f", ev.Score),
			"size", ev.Item.SizeBytes, "reason", ev.Reason)

		itemsToProcess, err := o.expandCollections(ectx, ev, skipped)
		if err != nil {
			skipped.failed++
			bytesSelected += ev.Item.SizeBytes
			continue
		}

		// Dispatch each item through the appropriate mode
		for j, pi := range itemsToProcess {
			if ectx.queueFull {
				ectx.groupAcc.QueueFullSkipped += len(itemsToProcess) - j
				break
			}
			key := db.ItemKey(pi.item.IntegrationID, pi.item.ExternalID)
			if _, held := ectx.holds[key]; held {
				continue
			}
			queued, freed := 0, pi.item.SizeBytes
			if !ectx.acc.dispatched[key] {
				queued, freed = o.dispatchByMode(ectx, pi, &pendingBatch, &sunsetBatch)
				ectx.acc.dispatched[key] = freed > 0
			}
			deletionsQueued += queued
			if pi.diskGroupID == ectx.group.ID {
				bytesSelected += pi.item.SizeBytes
				bytesFreed += freed
				if freed < pi.item.SizeBytes {
					skipped.failed++
				}
			}
		}
	}

	o.flushSunsetBatch(ectx, sunsetBatch)
	o.flushPendingBatch(ectx, pendingBatch)
	if ectx.group.Mode == db.ModeApproval {
		ectx.acc.approvalsOf(ectx.group.ID).evaluated = true
	}

	return deletionsQueued, bytesFreed
}

// countNeeded returns how many of these candidates it takes to free the given space.
func countNeeded(candidates []engine.EvaluatedItem, bytes int64) int {
	for i, ev := range candidates {
		if bytes <= 0 {
			return i
		}
		bytes -= ev.Item.SizeBytes
	}
	return len(candidates)
}

// reportShortfall logs and shows that a run could not free enough on a disk group.
// It does nothing if missing is not positive. A full deletion queue is reported
// elsewhere, and says nothing about whether there is enough to delete.
func (o *Orchestrator) reportShortfall(ectx *evaluationContext, missing int64, skipped skipStats) {
	if missing <= 0 || ectx.queueFull {
		return
	}
	ectx.groupAcc.MissingBytes = missing
	slog.Warn("Could not free enough — the disk group stays above its target",
		"component", "poller", "mount", ectx.group.MountPath, "mode", ectx.group.Mode,
		"missingBytes", missing,
		"candidates", len(ectx.scoredCandidates),
		"skippedZeroScore", skipped.zeroScore,
		"skippedSnoozed", skipped.snoozed,
		"skippedCollection", skipped.collection,
		"failed", skipped.failed)
	o.bus.Publish(events.TargetNotReachedEvent{
		DiskGroupID:  ectx.group.ID,
		MountPath:    ectx.group.DiskID().String(),
		MissingBytes: missing,
		Skipped:      skipped.snoozed + skipped.collection,
		Failed:       skipped.failed,
	})
}

// dispatchSunsetEscalateLive is escalate ladder step 3: if releasing holds
// did not meet the action budget, admit additional candidates from the same
// scored set that are not already held, as immediate live deletes. Same
// filter/expand as Admit. EnqueuedMode stays sunset so a later mode change
// still cancels these jobs. Returns the number of deletions queued, the bytes they
// free, and what was skipped.
func (o *Orchestrator) dispatchSunsetEscalateLive(ectx *evaluationContext, remainingBytes int64) (int, int64, skipStats) {
	filtered, skipped := filterCandidates(ectx.scoredCandidates, ectx.snoozedKeys)
	ectx.collections = make(map[collectionKey]*collection)
	ectx.escalating = true

	// As in dispatchFiltered, items that failed count as selected.
	var bytesSelected, bytesFreed int64
	var queued int

	for i, ev := range filtered {
		if bytesSelected >= remainingBytes {
			break
		}
		if ectx.queueFull {
			ectx.groupAcc.QueueFullSkipped += countNeeded(filtered[i:], remainingBytes-bytesSelected)
			break
		}

		itemsToProcess, err := o.expandCollections(ectx, ev, &skipped)
		if err != nil {
			skipped.failed++
			bytesSelected += ev.Item.SizeBytes
			continue
		}

		for j, pi := range itemsToProcess {
			if ectx.queueFull {
				ectx.groupAcc.QueueFullSkipped += len(itemsToProcess) - j
				break
			}
			if bytesSelected >= remainingBytes {
				break
			}
			key := db.ItemKey(pi.item.IntegrationID, pi.item.ExternalID)
			if _, held := ectx.holds[key]; held {
				continue
			}
			n, freed := o.queueSunsetEscalateLive(ectx, pi)
			queued += n
			bytesSelected += pi.item.SizeBytes
			bytesFreed += freed
			if freed < pi.item.SizeBytes {
				skipped.failed++
			}
		}
	}

	if queued > 0 {
		o.bus.Publish(events.SunsetEscalatedEvent{
			DiskGroupID:  ectx.group.ID,
			ItemsExpired: queued,
			BytesFreed:   bytesFreed,
		})
		slog.Warn("Sunset escalation step 3 — live-admitted unheld candidates",
			"component", "poller", "mount", ectx.group.MountPath,
			"queued", queued, "bytes", bytesFreed)
	}

	return queued, bytesFreed, skipped
}

// queueSunsetEscalateLive enqueues one unheld candidate as a live engine
// delete without flipping the group to auto.
func (o *Orchestrator) queueSunsetEscalateLive(ectx *evaluationContext, pi processItem) (int, int64) {
	if ectx.registry == nil {
		return 0, 0
	}
	deleter, err := ectx.registry.Deleter(pi.item.IntegrationID)
	if err != nil {
		slog.Error("Integration not registered as MediaDeleter", "component", "poller",
			"integrationId", pi.item.IntegrationID, "error", err)
		return 0, 0
	}

	addImportExclusion, err := o.addImportExclusion(ectx, pi)
	if err != nil {
		return 0, 0
	}

	if err := o.deletion.QueueFromEngine(services.EngineDeleteRequest{
		Client:             deleter,
		Item:               pi.item,
		Score:              pi.score,
		Factors:            pi.factors,
		RunStatsID:         ectx.runStatsID,
		DiskGroupID:        ectx.group.ID,
		CollectionGroup:    pi.collectionGroup,
		AddImportExclusion: addImportExclusion,
		EnqueuedMode:       db.ModeSunset,
	}); err != nil {
		if errors.Is(err, services.ErrDeletionQueueFull) {
			ectx.queueFull = true
			ectx.groupAcc.QueueFullSkipped++
		}
		return 0, 0
	}
	ectx.groupAcc.Candidates++
	ectx.groupAcc.FreedBytes += pi.item.SizeBytes

	slog.Info("Engine action taken", "component", "poller",
		"media", pi.item.Title, "action", "sunset_escalate_live", "score", pi.score,
		"freed", pi.item.SizeBytes, "collectionGroup", pi.collectionGroup)
	return 1, pi.item.SizeBytes
}

// addImportExclusion reports whether deleting an item should also exclude it from
// future imports. It logs a failure; the caller skips the item.
func (o *Orchestrator) addImportExclusion(ectx *evaluationContext, pi processItem) (bool, error) {
	cfg, err := o.getIntegrationConfig(ectx, pi.item.IntegrationID)
	if err != nil {
		slog.Error("Failed to load integration settings, skipping item", "component", "poller",
			"media", pi.item.Title, "integrationID", pi.item.IntegrationID, "error", err)
		return false, err
	}
	return cfg == nil || cfg.AddImportExclusion, nil
}

// getIntegrationConfig returns the cached integration config, fetching from
// the service if not yet cached. Returns nil if the integration does not exist.
func (o *Orchestrator) getIntegrationConfig(ectx *evaluationContext, id uint) (*db.IntegrationConfig, error) {
	if cfg, ok := ectx.integrationConfigCache[id]; ok {
		return cfg, nil
	}
	cfg, err := o.integrations.GetByID(id)
	if err != nil && !errors.Is(err, services.ErrNotFound) {
		return nil, err
	}
	ectx.integrationConfigCache[id] = cfg
	return cfg, nil
}

// normalizePath converts backslash path separators to forward slashes for
// consistent cross-platform path comparison. Duplicated from poller (fetch /
// mount matching still live there) so this package does not import poller.
func normalizePath(p string) string {
	return strings.ReplaceAll(p, `\`, "/")
}
