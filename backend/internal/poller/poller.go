// Package poller is the clock and I/O shell for capacity evaluation:
// timer, fetch/enrich, disk upsert, and finalize. The product loop lives
// in internal/orchestrator.
package poller

import (
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/engine"
	"capacitarr/internal/events"
	"capacitarr/internal/integrations"
	"capacitarr/internal/notifications"
	"capacitarr/internal/orchestrator"
	"capacitarr/internal/services"
)

// RunAccumulator is the per-cycle metrics bag written by the orchestrator
// and read by finalizeCycle. The type lives with the product loop it measures.
type RunAccumulator = orchestrator.RunAccumulator

// NewRunAccumulator creates a RunAccumulator with an initialized map.
func NewRunAccumulator() *RunAccumulator {
	return orchestrator.NewRunAccumulator()
}

// Poller is the clock and I/O shell: timer, fetch/enrich, disk upsert,
// and finalize. The product loop (score → filter → expand → dispatch)
// lives on orchestrator.Orchestrator.
type Poller struct {
	reg      *services.Registry
	orch     *orchestrator.Orchestrator
	done     chan struct{}
	stopped  chan struct{}
	started  atomic.Bool
	stopOnce sync.Once
}

// New creates a new Poller bound to the given service registry.
// The orchestrator is constructed once with narrow interfaces — not the
// whole Registry.
func New(reg *services.Registry) *Poller {
	return &Poller{
		reg:     reg,
		orch:    newOrchestrator(reg),
		done:    make(chan struct{}),
		stopped: make(chan struct{}),
	}
}

func newOrchestrator(reg *services.Registry) *orchestrator.Orchestrator {
	return orchestrator.New(orchestrator.Deps{
		Approval:     reg.Approval,
		Deletion:     reg.Deletion,
		Integrations: reg.Integration,
		Sunset:       reg.Sunset,
		Bus:          reg.Bus,
		SunsetDeps: services.SunsetDeps{
			Deletion:      reg.Deletion,
			Engine:        reg.Engine,
			Settings:      reg.Settings,
			PosterOverlay: reg.PosterOverlay,
			Mapping:       reg.Mapping,
		},
	})
}

// Start begins the continuous polling loop. Call Stop() to terminate.
//
// The poller subscribes to the EventBus to receive:
//   - ManualRunTriggeredEvent: immediate engine run
//   - SettingsChangedEvent: reset the poll timer to pick up interval changes
func (p *Poller) Start() {
	if !p.started.CompareAndSwap(false, true) {
		return
	}

	busCh := p.reg.Bus.Subscribe()

	go func() {
		defer close(p.stopped)
		defer p.reg.Bus.Unsubscribe(busCh)

		// Run immediately on startup so users see results without waiting
		// for the first poll interval to elapse.
		p.safePoll()

		timer := time.NewTimer(p.getPollInterval())
		defer timer.Stop()
		for {
			select {
			case <-timer.C:
				p.safePoll()
				timer.Reset(p.getPollInterval())
			case evt := <-busCh:
				switch evt.(type) {
				case events.ManualRunTriggeredEvent:
					slog.Info("Manual run triggered via API", "component", "poller")
					p.safePoll()
					// Don't reset the timer — let the next scheduled tick proceed normally
				case events.SettingsChangedEvent:
					slog.Info("Settings changed, resetting poll timer", "component", "poller")
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					timer.Reset(p.getPollInterval())
				}
			case <-p.done:
				return
			}
		}
	}()
}

// Stop signals the poller goroutine to exit and waits for it to finish.
// Safe to call if Start was never invoked.
func (p *Poller) Stop() {
	p.stopOnce.Do(func() {
		close(p.done)
	})
	if p.started.Load() {
		<-p.stopped
	}
}

// getPollInterval reads PollIntervalSeconds from the database preference set.
// Falls back to 300s (5 min) if it is not set or below 60s.
func (p *Poller) getPollInterval() time.Duration {
	prefs, err := p.reg.Settings.GetPreferences()
	if err != nil {
		return 5 * time.Minute
	}
	secs := prefs.PollIntervalSeconds
	if secs < 60 {
		secs = 300
	}
	return time.Duration(secs) * time.Second
}

// safePoll wraps poll() with panic recovery so a single failing cycle
// doesn't crash the entire poller goroutine.
func (p *Poller) safePoll() {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("Panic recovered in poll cycle", "component", "poller", "panic", r)
			p.reg.Engine.SetRunning(false) // ensure the lock is released

			// Publish EngineErrorEvent so subscribers (notifications, SSE) can
			// report the failure to the user.
			p.reg.Bus.Publish(events.EngineErrorEvent{
				Error: fmt.Sprintf("panic: %v", r),
			})

			// Clear potentially stale preview cache so the next successful
			// cycle rebuilds it from scratch.
			p.reg.Preview.InvalidatePreviewCache("panic recovery")
		}
	}()
	p.poll()
}

// pollContext bundles the per-cycle state loaded during prepareContext()
// and shared across the poll sub-functions.
type pollContext struct {
	bus            *events.EventBus
	pollStart      time.Time
	acc            *RunAccumulator
	configs        []db.IntegrationConfig
	prefs          db.PreferenceSet
	weights        map[string]int
	rules          []db.CustomRule
	runStatsID     uint
	fetched        fetchResult
	assigned       diskAssignment
	evalCtx        *engine.EvaluationContext
	diskGroupModes map[uint]string // per-group modes collected during processDisks
	choices        db.DiskChoices  // which disk each integration uses at a path
}

func (p *Poller) poll() {
	// Until everything is deleted, the disks look too full and the same space would be
	// freed twice.
	if !p.reg.Engine.BeginRun() {
		slog.Info("Skipping this run, because the previous one or its deletions are still in progress", "component", "poller")
		return
	}
	defer p.reg.Engine.SetRunning(false)

	p.reg.Deletion.CheckStuck()

	pctx, ok := p.prepareContext()
	if !ok {
		return
	}

	p.finalizeCycle(pctx, p.processDisks(pctx))
}

// prepareContext loads all configuration, fetches integration data, runs
// enrichment, and builds the evaluation context. Returns false if the cycle
// should be aborted (e.g., missing config).
func (p *Poller) prepareContext() (*pollContext, bool) {
	bus := p.reg.Bus
	pollStart := time.Now()

	// Clean expired snoozes at the start of each cycle
	if count, err := p.reg.Approval.CleanExpiredSnoozes(); err != nil {
		slog.Error("Failed to clean expired snoozes", "component", "poller", "error", err)
	} else if count > 0 {
		slog.Info("Cleaned expired snoozes at cycle start", "component", "poller", "count", count)
	}

	// Increment lifetime engine runs counter via service
	if err := p.reg.Metrics.IncrementEngineRuns(); err != nil {
		slog.Error("Failed to increment engine runs", "component", "poller", "error", err)
	}

	acc := NewRunAccumulator()

	configs, err := p.reg.Integration.ListEnabled()
	if err != nil {
		slog.Error("Failed to load integrations", "component", "poller", "operation", "load_integrations", "error", err)
		bus.Publish(events.EngineErrorEvent{Error: fmt.Sprintf("failed to load integrations: %v", err)})
		return nil, false
	}

	prefs, err := p.reg.Settings.GetPreferences()
	if err != nil {
		slog.Error("Failed to load preferences", "component", "poller", "operation", "load_preferences", "error", err)
		return nil, false
	}

	weights, err := p.reg.Settings.GetWeightMap()
	if err != nil {
		slog.Error("Failed to load scoring factor weights", "component", "poller", "operation", "load_weights", "error", err)
		return nil, false
	}

	// Create engine run stats row via service
	runStats, err := p.reg.Engine.CreateRunStats()
	if err != nil {
		slog.Error("Failed to create engine run stats", "component", "poller", "operation", "create_stats", "error", err)
	}
	var runStatsID uint
	if runStats != nil {
		runStatsID = runStats.ID
	}

	// Publish engine start event (disk group modes are populated during processDisks)
	bus.Publish(events.EngineStartEvent{})

	slog.Debug("Poll cycle starting", "component", "poller",
		"enabledIntegrations", len(configs),
		"pollInterval", prefs.PollIntervalSeconds)

	if len(configs) == 0 {
		slog.Debug("No enabled integrations, marking all disk groups stale", "component", "poller")
		if marked, markErr := p.reg.DiskGroup.MarkAllStale(); markErr != nil {
			slog.Error("Failed to mark disk groups stale", "component", "poller", "error", markErr)
		} else if marked > 0 {
			slog.Info("Marked all disk groups stale (no enabled integrations)", "component", "poller", "count", marked)
		}
		if reaped, reapErr := p.reg.DiskGroup.ReapStale(prefs.DiskGroupGracePeriodDays); reapErr != nil {
			slog.Error("Failed to reap stale disk groups", "component", "poller", "error", reapErr)
		} else if reaped > 0 {
			slog.Info("Reaped expired stale disk groups", "component", "poller", "count", reaped)
		}
		return nil, false
	}

	rules, err := p.reg.Rules.List()
	if err != nil {
		slog.Error("Failed to load custom rules", "component", "poller", "operation", "load_rules", "error", err)
		return nil, false
	}

	// Without the choices, items could be deleted from the wrong disk.
	choices, err := p.reg.DiskGroup.DiskChoices()
	if err != nil {
		slog.Error("Failed to load disk choices", "component", "poller", "operation", "load_disk_choices", "error", err)
		bus.Publish(events.EngineErrorEvent{Error: fmt.Sprintf("failed to load disk choices: %v", err)})
		return nil, false
	}

	knownGroups, err := p.reg.DiskGroup.ListWithIntegrations()
	if err != nil {
		slog.Error("Failed to load disk groups", "component", "poller", "operation", "load_disk_groups", "error", err)
		bus.Publish(events.EngineErrorEvent{Error: fmt.Sprintf("failed to load disk groups: %v", err)})
		return nil, false
	}

	// Fetch media items, disk space, and build registry+pipeline from healthy integrations.
	// The health service determines which integrations are reachable; the poller
	// reports data-fetch failures/successes back to keep health state current.
	fetched := fetchAllIntegrations(p.reg.Integration, p.reg.Health)

	// Enrich items using the pluggable enrichment pipeline
	var enrichStats integrations.EnrichmentStats
	if fetched.pipeline != nil {
		enrichStats = fetched.pipeline.Run(fetched.allItems)

		bus.Publish(events.EnrichmentCompleteEvent{
			EnrichersRun:   enrichStats.EnrichersRun,
			ItemsProcessed: enrichStats.ItemsProcessed,
			TotalMatches:   enrichStats.TotalMatches,
			ZeroMatchers:   enrichStats.ZeroMatchers,
			Timestamp:      time.Now().UTC(),
		})
	}

	missing := slices.Concat(fetched.missing, enrichStats.Missing)
	needed := services.NeededData(missing, rules, configs)
	// Without any media, nobody asked for its data, and nothing can be deleted anyway.
	if len(fetched.allItems) > 0 {
		p.reg.DiskGroup.SetMissingData(needed)
	}
	// Queued deletions are checked against this data
	p.reg.Preview.SetLibrary(services.Library{Items: fetched.allItems, Missing: missing, Incomplete: len(needed) > 0})

	// Populate persistent media server ID mapping table
	if fetched.registry != nil && p.reg.Mapping != nil {
		p.populateMediaServerMappings(fetched.registry, fetched.allItems)
	}

	// Build EvaluationContext AFTER fetch + enrichment
	configTypes := make([]string, len(configs))
	for i, cfg := range configs {
		configTypes[i] = cfg.Type
	}
	evalCtx := engine.NewEvaluationContext(configTypes, p.reg.Health.UnhealthyTypes())
	if len(enrichStats.FailedCapabilities) > 0 {
		failedCaps := make(map[string]bool, len(enrichStats.FailedCapabilities))
		for _, cap := range enrichStats.FailedCapabilities {
			failedCaps[cap] = true
		}
		evalCtx.FailedEnrichmentCapabilities = failedCaps
	}

	return &pollContext{
		bus:        bus,
		pollStart:  pollStart,
		acc:        acc,
		configs:    configs,
		prefs:      prefs,
		weights:    weights,
		rules:      rules,
		runStatsID: runStatsID,
		fetched:    fetched,
		assigned:   assignDisks(fetched, knownGroups, choices),
		choices:    choices,
		evalCtx:    evalCtx,
	}, true
}

// processDisks upserts the disk groups of the discovered disks that hold media, records
// history snapshots, and then evaluates each group.
// Returns the total deletions queued.
func (p *Poller) processDisks(pctx *pollContext) int {
	assigned := pctx.assigned
	mediaDisks := make(map[db.DiskID]bool, len(assigned.disks))
	for diskID := range assigned.disks {
		mediaDisks[diskID] = true
	}

	slog.Info("Processing disk groups", "component", "poller",
		"mediaDisks", len(mediaDisks))

	anyThresholdBreached := false
	groups := make([]db.DiskGroup, 0, len(assigned.disks))
	layout := db.DiskLayout{Disks: slices.Collect(maps.Keys(mediaDisks)), Choices: pctx.choices, Unmeasured: pctx.fetched.unmeasured}
	for diskID, disk := range assigned.disks {
		mountPath := diskID.MountPath
		usedBytes := disk.TotalBytes - disk.FreeBytes

		effectiveTotal := disk.TotalBytes
		usedPct := float64(0)
		if effectiveTotal > 0 {
			usedPct = float64(usedBytes) / float64(effectiveTotal) * 100
		}

		slog.Info("Measured disk group", "component", "poller",
			"mount", mountPath,
			"diskNumber", diskID.Number,
			"totalBytes", disk.TotalBytes,
			"usedBytes", usedBytes,
			"usedPct", fmt.Sprintf("%.1f%%", usedPct),
			"freeBytes", disk.FreeBytes)

		// Upsert DiskGroup via service
		group, upsertErr := p.reg.DiskGroup.Upsert(disk, diskID.Number)
		if upsertErr != nil {
			slog.Error("Failed to upsert disk group", "component", "poller", "mount", mountPath, "error", upsertErr)
			continue
		}
		group.TotalBytes = disk.TotalBytes
		group.UsedBytes = usedBytes

		// Pause this run even if that cannot be saved.
		if !group.AwaitingDiskChoice && services.NeedsDiskChoice(diskID, assigned.readings[diskID], pctx.choices) {
			group.AwaitingDiskChoice = true
			if err := p.reg.DiskGroup.RequestDiskChoice(group, assigned.readings[diskID]); err != nil {
				slog.Error("Failed to save the pause of a disk group", "component", "poller", "mount", mountPath, "error", err)
			}
		}

		// Also called without any, because that ends the pause
		p.reg.DiskGroup.SetRecycleBins(group, recycleBinsOn(diskID, pctx, layout))

		// Record per-group mode for events and stats
		if pctx.diskGroupModes == nil {
			pctx.diskGroupModes = make(map[uint]string)
		}
		pctx.diskGroupModes[group.ID] = group.Mode

		// Track threshold breaches across all disk groups
		groupEffective := group.EffectiveTotalBytes()
		if groupEffective > 0 {
			groupPct := float64(group.UsedBytes) / float64(groupEffective) * 100
			if groupPct >= group.ThresholdPct {
				anyThresholdBreached = true
			}
		}

		// Sync integration links for this disk group
		users := slices.Collect(maps.Keys(assigned.readings[diskID]))
		if linkErr := p.reg.DiskGroup.SyncIntegrationLinks(group.ID, users, assigned.offline...); linkErr != nil {
			slog.Error("Failed to sync integration links", "component", "poller",
				"mount", mountPath, "error", linkErr)
		}

		// Record LibraryHistory snapshot via service
		if err := p.reg.Metrics.RecordLibraryHistory(group.ID, disk.TotalBytes, usedBytes); err != nil {
			slog.Error("Failed to save capacity record", "component", "poller", "operation", "save_capacity",
				"mount", mountPath, "error", err)
		}

		groups = append(groups, *group)
	}

	// Evaluate only now, because a collection can be on several disks. Whether it may
	// be deleted depends on the current state of all of them.
	var totalDeletionsQueued int
	unloaded := make(map[uint]bool, len(pctx.fetched.missing))
	for _, m := range pctx.fetched.missing {
		unloaded[m.IntegrationID] = true
	}
	disks := orchestrator.Disks{Layout: layout, Groups: groups, Unloaded: unloaded}
	for _, group := range groups {
		queued := p.orch.EvaluateDiskGroup(pctx.acc, group, disks, pctx.fetched.allItems, pctx.fetched.registry, pctx.runStatsID, pctx.prefs, pctx.weights, pctx.rules, pctx.evalCtx)
		totalDeletionsQueued += queued
		if ga := pctx.acc.Groups[group.ID]; ga != nil && group.Mode != db.ModeDryRun {
			if pctx.prefs.DeletionsEnabled {
				ga.Sent = queued
			} else {
				ga.Simulated = queued
			}
		}
	}
	p.orch.SettleApprovals(pctx.acc)

	for _, u := range assigned.undecided {
		if err := p.reg.DiskGroup.RequestDiskFor(u.MountPath, u.IntegrationID); err != nil {
			slog.Error("Failed to ask for the disk of an integration", "component", "poller",
				"integrationID", u.IntegrationID, "mount", u.MountPath, "error", err)
		}
	}

	// Clear approval queue when ALL disk groups are below threshold.
	if !anyThresholdBreached && len(mediaDisks) > 0 {
		if cleared, err := p.reg.Approval.ClearQueue(); err != nil {
			slog.Error("Failed to clear approval queue", "component", "poller", "error", err)
		} else if cleared > 0 {
			slog.Info("Approval queue cleared (all disks below threshold)",
				"component", "poller", "clearedCount", cleared)
		}
	}

	// Clean up orphaned disk groups that are no longer media mounts.
	if len(mediaDisks) == 0 && !pctx.fetched.anyDiskSuccess {
		slog.Warn("Skipping disk group reconciliation — no disk reporters returned data",
			"component", "poller")
	} else if stale, cleanErr := p.reg.DiskGroup.ReconcileActiveDisks(mediaDisks); cleanErr != nil {
		slog.Error("Failed to reconcile disk groups", "component", "poller", "error", cleanErr)
	} else if stale > 0 {
		slog.Info("Marked orphaned disk groups stale", "component", "poller", "count", stale)
	}

	// Reap stale disk groups whose grace period has expired
	if reaped, reapErr := p.reg.DiskGroup.ReapStale(pctx.prefs.DiskGroupGracePeriodDays); reapErr != nil {
		slog.Error("Failed to reap stale disk groups", "component", "poller", "error", reapErr)
	} else if reaped > 0 {
		slog.Info("Reaped expired stale disk groups", "component", "poller", "count", reaped)
	}

	return totalDeletionsQueued
}

// digestGroups returns what the summary of a run says about each disk, in the same order
// in every run.
func digestGroups(acc *RunAccumulator) []notifications.GroupDigest {
	groups := make([]notifications.GroupDigest, 0, len(acc.Groups))
	for _, id := range slices.Sorted(maps.Keys(acc.Groups)) {
		ga := acc.Groups[id]
		groups = append(groups, notifications.GroupDigest{
			MountPath:          ga.MountPath,
			Mode:               ga.Mode,
			Evaluated:          int(ga.Evaluated),
			Candidates:         int(ga.Candidates),
			Sent:               ga.Sent,
			Simulated:          ga.Simulated,
			FreedBytes:         ga.FreedBytes,
			DiskUsagePct:       ga.DiskUsagePct,
			DiskThreshold:      ga.DiskThreshold,
			DiskTargetPct:      ga.DiskTargetPct,
			CollectionsDeleted: int(ga.Collections),
			SunsetQueued:       ga.SunsetQueued,
			SunsetSaved:        ga.SunsetSaved,
			QueueFullSkipped:   ga.QueueFullSkipped,
			MissingBytes:       ga.MissingBytes,
			CleanupNeeded:      ga.CleanupNeeded,
			PauseReason:        ga.PauseReason,
			FailReason:         ga.FailReason,
		})
	}
	return groups
}

// finalizeCycle persists run stats, flushes notifications, populates the
// preview cache, and publishes the engine complete event.
func (p *Poller) finalizeCycle(pctx *pollContext, totalDeletionsQueued int) {
	p.reg.Deletion.SignalBatchSize(totalDeletionsQueued)

	// Read per-run stats from the accumulator
	evaluated, candidates, protected, _, freedBytes := pctx.acc.Totals()

	// Store per-disk-group modes on the engine run stats row
	if pctx.runStatsID > 0 {
		dgModes := make(map[uint]string, len(pctx.acc.Groups))
		for groupID, ga := range pctx.acc.Groups {
			dgModes[groupID] = ga.Mode
		}
		if modesErr := p.reg.Engine.SetDiskGroupModes(pctx.runStatsID, dgModes); modesErr != nil {
			slog.Error("Failed to set disk group modes on run stats",
				"component", "poller", "error", modesErr)
		}
	}

	// Flush cycle digest notification
	p.reg.NotificationDispatch.FlushCycleDigest(notifications.CycleDigest{
		Groups:     digestGroups(pctx.acc),
		DurationMs: time.Since(pctx.pollStart).Milliseconds(),
	})

	// Persist run stats — avoid double-counting freed bytes when any group is in auto or sunset mode.
	// In these modes, IncrementDeletedStats() accumulates actual freed bytes per-item,
	// so we zero the engine-level estimate to prevent double-counting.
	writeFreedBytes := freedBytes
	for _, mode := range pctx.diskGroupModes {
		if mode == db.ModeAuto || mode == db.ModeSunset {
			writeFreedBytes = 0
			break
		}
	}

	if pctx.runStatsID == 0 {
		slog.Warn("Skipping engine run stats update — stats row was not created", "component", "poller")
	} else if err := p.reg.Engine.UpdateRunStats(pctx.runStatsID, int(evaluated), int(candidates), totalDeletionsQueued, writeFreedBytes, time.Since(pctx.pollStart).Milliseconds()); err != nil {
		slog.Error("Failed to update engine run stats", "component", "poller", "error", err)
	}

	// Sync per-run stats to EngineService for API consumers
	p.reg.Engine.SetLastRunStats(int(evaluated), int(candidates), int(protected))

	// Populate preview cache with already-fetched and enriched items
	p.reg.Preview.SetPreviewCache(pctx.fetched.allItems, pctx.prefs, pctx.weights, pctx.rules, pctx.evalCtx)

	// Persist per-disk-group modes on the run stats row
	if pctx.runStatsID != 0 {
		if err := p.reg.Engine.SetDiskGroupModes(pctx.runStatsID, pctx.diskGroupModes); err != nil {
			slog.Error("Failed to persist disk group modes", "component", "poller", "error", err)
		}
	}

	// Publish engine complete event
	pctx.bus.Publish(events.EngineCompleteEvent{
		Evaluated:        int(evaluated),
		Candidates:       int(candidates),
		DurationMs:       time.Since(pctx.pollStart).Milliseconds(),
		DiskGroupModes:   pctx.diskGroupModes,
		FreedBytes:       freedBytes,
		CompletedAtEpoch: time.Now().UTC().Unix(),
		DeletionsPending: p.reg.Deletion.Busy(),
	})

	slog.Debug("Poll cycle complete", "component", "poller",
		"duration", time.Since(pctx.pollStart).String(),
		"totalItems", len(pctx.fetched.allItems),
		"evaluated", evaluated,
		"candidates", candidates,
		"protected", protected)
}

// populateMediaServerMappings extracts TMDb→NativeID mappings from all media
// server integrations and persists them via MappingService.BulkUpsert(). Titles
// come from the *arr items.
// This runs once per poll cycle.
func (p *Poller) populateMediaServerMappings(registry *integrations.IntegrationRegistry, allItems []integrations.MediaItem) {
	titles := make(map[integrations.TMDbKey]string, len(allItems))
	for _, item := range allItems {
		if key := item.TMDbKey(); !key.IsZero() {
			titles[key] = item.Title
		}
	}

	rawMaps := registry.BuildTMDbToNativeIDMaps()

	cycleStart := time.Now().UTC()

	for integrationID, idMap := range rawMaps {
		mappings := make([]db.MediaServerMapping, 0, len(idMap))
		for key, nativeID := range idMap {
			mappings = append(mappings, db.MediaServerMapping{
				TmdbID:        key.ID,
				MediaType:     string(key.Kind),
				IntegrationID: integrationID,
				NativeID:      nativeID,
				Title:         titles[key],
			})
		}

		if err := p.reg.Mapping.BulkUpsert(mappings); err != nil {
			slog.Error("Failed to populate media server mappings",
				"component", "poller", "integrationID", integrationID, "error", err)
			continue
		}

		// Layer 2: Log stale mappings not seen in this poll cycle.
		// Mappings whose updated_at was not touched by BulkUpsert represent
		// items no longer present on this media server.
		if stale, err := p.reg.Mapping.TouchedBefore(integrationID, cycleStart); err == nil && stale > 0 {
			slog.Debug("Stale media server mappings detected (not seen in this poll cycle)",
				"component", "poller", "integrationID", integrationID, "staleCount", stale)
		}
	}
}

// normalizePath converts backslash path separators to forward slashes for
// consistent cross-platform path comparison. This is necessary because *arr
// services running on Windows return backslash paths (e.g. H:\Movies), but
// Capacitarr runs in Docker (Linux). We use strings.ReplaceAll instead of
// filepath.ToSlash because the latter only converts the OS-native separator,
// and on Linux backslash is not treated as a path separator.
func normalizePath(p string) string {
	return strings.ReplaceAll(p, `\`, "/")
}

// findMediaMounts returns only the mount paths that are the most specific match
// for at least one root folder. For example, if mounts are ["/", "/media"] and
// root folder is "/media/movies", only "/media" is returned (not "/").
//
// Paths are normalized to forward slashes before comparison to handle Windows
// *arr instances that return backslash paths (e.g. H:\Movies).
func findMediaMounts(diskMap map[string]integrations.DiskSpace, rootFolders map[string]bool) map[string]bool {
	mediaMounts := make(map[string]bool)

	// Collect available mount paths for diagnostic logging on failure
	availableMounts := make([]string, 0, len(diskMap))
	for mountPath := range diskMap {
		availableMounts = append(availableMounts, mountPath)
	}

	for rf := range rootFolders {
		cleanRF := strings.TrimRight(normalizePath(rf), "/")
		bestMount := ""
		bestLen := 0

		for mountPath := range diskMap {
			cleanMount := strings.TrimRight(normalizePath(mountPath), "/")
			// Special case: root "/" matches everything
			if cleanMount == "" {
				if bestLen == 0 {
					bestMount = mountPath
				}
				continue
			}
			// Check if root folder lives under this mount
			if strings.HasPrefix(cleanRF, cleanMount+"/") || cleanRF == cleanMount {
				if len(cleanMount) > bestLen {
					bestLen = len(cleanMount)
					bestMount = mountPath
				}
			}
		}

		if bestMount != "" {
			mediaMounts[bestMount] = true
			slog.Debug("Matched root folder to mount", "component", "poller",
				"rootFolder", rf, "mount", bestMount)
		} else {
			slog.Warn("No disk mount matched root folder", "component", "poller",
				"rootFolder", rf, "availableMounts", availableMounts)
		}
	}

	// If we have both "/" and other more specific mounts, drop "/"
	// This handles Docker/container scenarios where different services
	// see different mount namespaces for the same underlying storage
	if len(mediaMounts) > 1 {
		for m := range mediaMounts {
			if strings.TrimRight(normalizePath(m), "/") == "" {
				slog.Debug("Dropping root mount '/' since more specific mounts exist", "component", "poller")
				delete(mediaMounts, m)
			}
		}
	}

	// Log summary for diagnostic purposes
	if len(mediaMounts) > 0 {
		slog.Debug("Mount matching complete", "component", "poller",
			"rootFolders", len(rootFolders), "diskEntries", len(diskMap),
			"matchedMounts", len(mediaMounts))
	} else if len(rootFolders) > 0 {
		slog.Warn("Mount matching complete with no matches", "component", "poller",
			"rootFolders", len(rootFolders), "diskEntries", len(diskMap),
			"matchedMounts", 0)
	}

	return mediaMounts
}
