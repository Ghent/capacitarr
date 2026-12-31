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
	ListSunsettedKeys(diskGroupID uint) (map[string]bool, error)
	BulkQueueSunset(items []db.SunsetQueueItem, deps services.SunsetDeps) (int, error)
	Review(diskGroupID uint, check services.SunsetCheck, deps services.SunsetDeps) (services.SunsetReview, error)
	Escalate(diskGroupID uint, targetBytes int64, deps services.SunsetDeps) (int64, int, error)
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
	snoozedKeys            map[string]bool
	sunsettedKeys          map[string]bool
	expandedCollections    map[string]bool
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
	// scoredCandidates is the full engine candidate list (not truncated
	// to the hold/action budget). Sunset escalate step 3 walks this set
	// so already-held prefix items cannot starve live extras.
	scoredCandidates []engine.EvaluatedItem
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
		slog.Warn("Skipping a disk group, because its cleanup is paused",
			"component", "poller", "mount", group.MountPath, "diskGroupID", group.ID,
			"awaitingDiskChoice", group.AwaitingDiskChoice, "stuckDeletions", len(group.StuckDeletions), "recycleBins", len(group.RecycleBins))
		return 0
	}

	policy := PolicyFor(group)
	if !policy.OK {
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
		expandedCollections:    make(map[string]bool),
		integrationConfigCache: make(map[uint]*db.IntegrationConfig),
		otherGroups:            make(map[uint]bool),
		snoozedKeys:            make(map[string]bool),
		sunsettedKeys:          make(map[string]bool),
	}

	// Look after the holds first. Their countdown is a promise, so this does not
	// depend on how full the disk is.
	var review services.SunsetReview
	if group.Mode == db.ModeSunset {
		var ok bool
		if review, ok = o.reviewSunset(ectx, allItems); !ok {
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
		ectx.skipSunsetAdmit = !o.loadSunsettedKeys(ectx, group)
	} else if !o.loadSnoozedKeys(ectx, group) {
		return 0
	}

	// Score and select candidates within the byte budget (action budget
	// for dry-run/approval/auto, hold budget for sunset).
	candidates, targetBytesToFree := o.scoreCandidates(ectx, currentPct, effectiveTotal, policy.BudgetFromPct())

	deletionsQueued := review.Queued
	if targetBytesToFree > 0 {
		filtered, skipStats := filterCandidates(candidates, ectx.snoozedKeys)
		deletionsQueued += o.dispatchFiltered(ectx, filtered, skipStats, targetBytesToFree)
	}

	// Duration-hold escalate: after Admit, free down to target (not
	// evaluateAt). Steps 1–2 release holds; step 3 live-admits unheld
	// candidates from the same score → filter → expand set.
	if policy.ShouldEscalate(currentPct) {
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
		freed, released, err := o.sunset.Escalate(group.ID, targetBytes, sunsetDeps)
		if err != nil {
			// Without the group's holds, step 3 could delete unheld items while
			// expired ones wait. Leave the group alone until the next run.
			slog.Error("Sunset escalation failed, skipping it for this run", "component", "poller",
				"mount", group.MountPath, "error", err)
			o.bus.Publish(events.EngineErrorEvent{
				Error: fmt.Sprintf("sunset escalation failed for %s: %v", group.DiskID(), err),
			})
			return deletionsQueued
		}
		groupAcc.FreedBytes += freed

		remaining := targetBytes - freed
		var liveQueued int
		if remaining > 0 && !ectx.skipSunsetAdmit {
			liveQueued = o.dispatchSunsetEscalateLive(ectx, remaining)
		}
		return deletionsQueued + released + liveQueued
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
// Without them, an item could get a second one.
func (o *Orchestrator) loadSunsettedKeys(ectx *evaluationContext, group db.DiskGroup) bool {
	keys, err := o.sunset.ListSunsettedKeys(group.ID)
	if err != nil {
		slog.Error("Failed to load sunsetted keys, skipping new sunset queueing",
			"component", "poller", "mount", group.MountPath, "error", err)
		return false
	}
	maps.Copy(ectx.sunsettedKeys, keys)
	return true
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

// scoreCandidates filters items to the mount path, runs engine evaluation,
// and selects candidates within the byte budget. budgetFromPct is the
// preset binding (targetPct for action budget, sunsetPct for hold budget).
// Returns the selected candidates and the target bytes to free.
func (o *Orchestrator) scoreCandidates(ectx *evaluationContext, currentPct float64, effectiveTotal int64, budgetFromPct float64) ([]engine.EvaluatedItem, int64) {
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
		return nil, 0
	}

	candidates := evalResult.CandidatesForDeletion(targetBytesToFree)

	slog.Info("Candidate selection for approval/deletion", "component", "poller",
		"mount", ectx.group.MountPath,
		"mode", ectx.group.Mode,
		"totalCandidates", len(evalResult.Candidates),
		"selectedCandidates", len(candidates),
		"targetBytesToFree", targetBytesToFree)

	return candidates, targetBytesToFree
}

// skipStats tracks how many candidates were skipped for each reason.
type skipStats struct {
	zeroScore           int
	snoozed             int
	collectionProtected int
	collectionOtherDisk int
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

// mayDeleteFrom reports whether this run may delete items from a disk group, because
// they are in a collection with an item that it selected. Another group must allow the
// same as the one that is cleaned: it has the same mode and is not paused. An
// escalation deletes without a countdown, which only the full disk itself justifies.
func (o *Orchestrator) mayDeleteFrom(ectx *evaluationContext, group db.DiskGroup) bool {
	if group.ID == ectx.group.ID {
		return true
	}
	if ectx.escalating || group.Mode != ectx.group.Mode || group.Paused() || !PolicyFor(group).OK {
		return false
	}
	if _, checked := ectx.otherGroups[group.ID]; !checked {
		ectx.otherGroups[group.ID] = o.loadSnoozedKeys(ectx, group) &&
			(group.Mode != db.ModeSunset || o.loadSunsettedKeys(ectx, group))
	}
	return ectx.otherGroups[group.ID]
}

// expandCollections resolves collection membership for a single candidate.
// When collection deletion is enabled, the trigger item is expanded into all
// collection members. Returns the items to process and whether the candidate
// was skipped (due to protection or snooze on a member, because a member is on a
// disk that this run may not delete from, or because its collection settings could
// not be loaded).
func (o *Orchestrator) expandCollections(ectx *evaluationContext, ev engine.EvaluatedItem, stats *skipStats) ([]processItem, bool) {
	items := []processItem{{item: ev.Item, diskGroupID: ectx.group.ID, score: ev.Score, factors: ev.Factors}}

	// Find collections where the source integration has collectionDeletion ON.
	var enabledCollections []string
	for _, colName := range ev.Item.Collections {
		sourceID, ok := ev.Item.CollectionSources[colName]
		if !ok {
			sourceID = ev.Item.IntegrationID
		}
		sourceCfg, err := o.getIntegrationConfig(ectx, sourceID)
		if err != nil {
			// Deleting the item alone would bypass members that are protected or snoozed.
			slog.Error("Failed to load collection settings, skipping candidate", "component", "poller",
				"media", ev.Item.Title, "integrationID", sourceID, "error", err)
			return nil, true
		}
		if sourceCfg != nil && sourceCfg.CollectionDeletion {
			enabledCollections = append(enabledCollections, colName)
		}
	}

	if len(enabledCollections) == 0 {
		return items, false
	}

	// Check if ALL enabled collections were already expanded
	allExpanded := true
	for _, colName := range enabledCollections {
		if !ectx.expandedCollections[colName] {
			allExpanded = false
			break
		}
	}
	if allExpanded {
		slog.Debug("Skipping already-expanded collection member", "component", "poller",
			"media", ev.Item.Title, "collections", strings.Join(enabledCollections, ", "))
		return nil, true // skip this candidate entirely
	}

	// Resolve members for each enabled collection, merging results.
	memberDedup := make(map[string]bool)
	var allMembers []integrations.MediaItem
	var resolvedCollections []string

	for _, colName := range enabledCollections {
		if ectx.expandedCollections[colName] {
			continue
		}

		var members []integrations.MediaItem

		// Strategy 1: Use CollectionResolver if available
		if resolver, ok := ectx.registry.CollectionResolver(ev.Item.IntegrationID); ok {
			resolved, resolveErr := resolver.ResolveCollectionMembers(ev.Item)
			if resolveErr != nil {
				slog.Error("Collection resolution failed, falling back to allItems scan", "component", "poller",
					"media", ev.Item.Title, "collection", colName, "error", resolveErr)
			} else if len(resolved) > 1 {
				members = resolved
			}
		}

		// Strategy 2: Scan allItems for siblings with the same collection name.
		if len(members) == 0 {
			for _, ai := range ectx.allItems {
				for _, c := range ai.Collections {
					if c == colName {
						members = append(members, ai)
						break
					}
				}
			}
		}

		if len(members) <= 1 {
			ectx.expandedCollections[colName] = true
			continue
		}

		for _, member := range members {
			key := member.ExternalID + "|" + fmt.Sprintf("%d", member.IntegrationID)
			if !memberDedup[key] {
				memberDedup[key] = true
				allMembers = append(allMembers, member)
			}
		}
		resolvedCollections = append(resolvedCollections, colName)
		ectx.expandedCollections[colName] = true
	}

	if len(allMembers) <= 1 {
		return items, false
	}

	collectionGroupName := strings.Join(resolvedCollections, ", ")

	// Without this, the mode and the pause of the other disk would be ignored.
	diskGroupIDs := make([]uint, len(allMembers))
	for i, member := range allMembers {
		group, ok := ectx.disks.groupOf(member)
		if !ok || !o.mayDeleteFrom(ectx, group) {
			slog.Info("Collection skipped — this run may not delete from the disk of a member", "component", "poller",
				"trigger", ev.Item.Title, "collection", collectionGroupName, "member", member.Title, "path", member.Path)
			stats.collectionOtherDisk++
			return nil, true
		}
		diskGroupIDs[i] = group.ID
	}

	// Check if any member is protected by always_keep rules
	for _, member := range allMembers {
		isProtected, _, _, _ := engine.ApplyRulesExported(member, ectx.rules)
		if isProtected {
			slog.Info("Collection skipped — member has always_keep rule", "component", "poller",
				"trigger", ev.Item.Title, "collection", collectionGroupName, "protectedMember", member.Title)
			stats.collectionProtected++
			return nil, true
		}
	}

	// Check if any member is snoozed
	for _, member := range allMembers {
		memberSnoozedKey := db.ItemKey(member.IntegrationID, member.ExternalID)
		if ectx.snoozedKeys[memberSnoozedKey] {
			slog.Info("Collection skipped — member is snoozed", "component", "poller",
				"trigger", ev.Item.Title, "collection", collectionGroupName, "snoozedMember", member.Title)
			stats.snoozed++
			return nil, true
		}
	}

	// Expand: replace the single trigger item with all collection members
	expanded := make([]processItem, 0, len(allMembers))
	for i, member := range allMembers {
		expanded = append(expanded, processItem{
			item:            member,
			diskGroupID:     diskGroupIDs[i],
			score:           ev.Score,
			factors:         ev.Factors,
			collectionGroup: collectionGroupName,
		})
	}

	ectx.groupAcc.Collections++
	slog.Info("Collection expanded for deletion", "component", "poller",
		"trigger", ev.Item.Title, "collections", collectionGroupName, "memberCount", len(allMembers))

	return expanded, false
}

// dispatchByMode routes a single processItem through the appropriate execution
// mode (auto, approval, dry-run, sunset). Returns (deletionsQueued, bytesFreed).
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
		if ectx.skipSunsetAdmit {
			return 0, 0
		}
		key := db.ItemKey(pi.item.IntegrationID, pi.item.ExternalID)
		if ectx.sunsettedKeys[key] {
			return 0, 0
		}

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
		slog.Error("Failed to queue sunset items", "component", "poller",
			"mount", ectx.group.MountPath, "error", err)
		return
	}
	for _, item := range sunsetBatch {
		ectx.sunsettedKeys[db.ItemKey(item.IntegrationID, item.ExternalID)] = true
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
		slog.Error("Failed to batch upsert approval queue items", "component", "poller",
			"mount", ectx.group.MountPath, "batchSize", len(pendingBatch), "error", err)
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

// dispatchFiltered runs collection expansion, mode dispatch, and queue
// reconciliation for all filtered candidates. Returns deletions queued.
func (o *Orchestrator) dispatchFiltered(ectx *evaluationContext, filtered []engine.EvaluatedItem, stats skipStats, targetBytesToFree int64) int {
	var bytesFreed int64
	var deletionsQueued int
	var pendingBatch []db.ApprovalQueueItem
	var sunsetBatch []db.SunsetQueueItem

	for i, ev := range filtered {
		if ectx.queueFull {
			remaining := len(filtered) - i
			ectx.groupAcc.QueueFullSkipped += remaining
			slog.Warn("Deletion queue full — pausing further dispatch for this disk group",
				"component", "poller", "mount", ectx.group.MountPath,
				"skipped", remaining, "queueFullSkipped", ectx.groupAcc.QueueFullSkipped)
			break
		}
		if bytesFreed >= targetBytesToFree {
			break
		}

		slog.Debug("Deletion candidate", "component", "poller",
			"media", ev.Item.Title, "score", fmt.Sprintf("%.4f", ev.Score),
			"size", ev.Item.SizeBytes, "reason", ev.Reason)

		// Expand collections if applicable
		itemsToProcess, skipped := o.expandCollections(ectx, ev, &stats)
		if skipped {
			continue
		}

		// Dispatch each item through the appropriate mode
		for j, pi := range itemsToProcess {
			if ectx.queueFull {
				ectx.groupAcc.QueueFullSkipped += len(itemsToProcess) - j
				break
			}
			key := db.ItemKey(pi.item.IntegrationID, pi.item.ExternalID)
			queued, freed := 0, pi.item.SizeBytes
			if !ectx.acc.dispatched[key] {
				queued, freed = o.dispatchByMode(ectx, pi, &pendingBatch, &sunsetBatch)
				ectx.acc.dispatched[key] = freed > 0
			}
			deletionsQueued += queued
			if pi.diskGroupID == ectx.group.ID {
				bytesFreed += freed
			}
		}
	}

	o.flushSunsetBatch(ectx, sunsetBatch)
	o.flushPendingBatch(ectx, pendingBatch)
	if ectx.group.Mode == db.ModeApproval {
		ectx.acc.approvalsOf(ectx.group.ID).evaluated = true
	}

	// Diagnostic summary
	if len(filtered) > 0 && deletionsQueued == 0 && ectx.groupAcc.Candidates == 0 {
		slog.Warn("All candidates were skipped — nothing queued for approval/deletion",
			"component", "poller", "mount", ectx.group.MountPath,
			"mode", ectx.group.Mode,
			"candidates", len(filtered),
			"skippedZeroScore", stats.zeroScore,
			"skippedSnoozed", stats.snoozed,
			"skippedCollectionProtected", stats.collectionProtected,
			"skippedCollectionOtherDisk", stats.collectionOtherDisk,
			"bytesFreedSoFar", bytesFreed)
	}

	return deletionsQueued
}

// dispatchSunsetEscalateLive is escalate ladder step 3: if releasing holds
// did not meet the action budget, admit additional candidates from the same
// scored set that are not already held, as immediate live deletes. Same
// filter/expand as Admit. EnqueuedMode stays sunset so a later mode change
// still cancels these jobs.
func (o *Orchestrator) dispatchSunsetEscalateLive(ectx *evaluationContext, remainingBytes int64) int {
	if remainingBytes <= 0 || ectx.skipSunsetAdmit {
		return 0
	}

	filtered, stats := filterCandidates(ectx.scoredCandidates, ectx.snoozedKeys)
	ectx.expandedCollections = make(map[string]bool)
	ectx.escalating = true

	var bytesFreed int64
	var queued int

	for i, ev := range filtered {
		if ectx.queueFull {
			ectx.groupAcc.QueueFullSkipped += len(filtered) - i
			break
		}
		if bytesFreed >= remainingBytes {
			break
		}

		itemsToProcess, skipped := o.expandCollections(ectx, ev, &stats)
		if skipped {
			continue
		}

		for j, pi := range itemsToProcess {
			if ectx.queueFull {
				ectx.groupAcc.QueueFullSkipped += len(itemsToProcess) - j
				break
			}
			if bytesFreed >= remainingBytes {
				break
			}
			key := db.ItemKey(pi.item.IntegrationID, pi.item.ExternalID)
			if ectx.sunsettedKeys[key] {
				continue
			}
			n, freed := o.queueSunsetEscalateLive(ectx, pi)
			queued += n
			bytesFreed += freed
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

	return queued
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
