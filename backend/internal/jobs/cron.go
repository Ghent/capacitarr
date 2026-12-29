// Package jobs manages scheduled background tasks and cron execution.
package jobs

import (
	"errors"
	"log/slog"
	"time"

	"capacitarr/internal/engine"
	"capacitarr/internal/services"

	"github.com/robfig/cron/v3"
)

// recoverJob logs and swallows a panic from a cron callback so one job
// cannot take down the scheduler.
func recoverJob(name string) {
	if rec := recover(); rec != nil {
		slog.Error("Panic recovered in cron job", "component", "jobs", "job", name, "panic", rec)
	}
}

// wrapJob returns fn wrapped with recoverJob so panics are isolated per job.
func wrapJob(name string, fn func()) func() {
	return func() {
		defer recoverJob(name)
		fn()
	}
}

// rollup aggregates history since the last checkpoint and then moves the
// checkpoint. After a failure it stays, so the next run covers the same period.
func rollup(reg *services.Registry, from, to string, period time.Duration) {
	start, err := reg.Metrics.GetRollupCheckpoint(to)
	if err != nil {
		slog.Error("Failed to load rollup checkpoint", "component", "jobs", "resolution", to, "error", err)
		return
	}
	end := time.Now().UTC().Truncate(period)
	if start.IsZero() || !end.After(start) {
		return
	}
	if err := reg.Metrics.RollupHistory(from, to, start, end); err != nil {
		slog.Error("Rollup failed", "component", "jobs", "resolution", to, "error", err)
		return
	}
	if err := reg.Metrics.SetRollupCheckpoint(to, end); err != nil {
		slog.Error("Failed to persist rollup checkpoint — next tick may reprocess data",
			"component", "jobs", "resolution", to, "error", err)
	}
}

// processSunset is the daily sunset job: it releases expired holds for deletion,
// rescores the pending ones, cleans up saved ones and refreshes posters.
func processSunset(reg *services.Registry) {
	// Build integration registry for label/poster operations
	registry, registryErr := reg.Integration.BuildIntegrationRegistry()
	if registryErr != nil {
		slog.Error("Failed to build integration registry for sunset cron", "component", "jobs", "error", registryErr)
	}

	// Load preferences and weights early — needed by rescore + poster overlay steps
	prefs, prefsErr := reg.Settings.GetPreferences()
	if prefsErr != nil {
		slog.Error("Failed to load preferences for sunset cron", "component", "jobs", "error", prefsErr)
	}
	weights, weightsErr := reg.Settings.GetWeightMap()
	if weightsErr != nil {
		slog.Error("Failed to load scoring weights for sunset cron", "component", "jobs", "error", weightsErr)
	}
	rules, rulesErr := reg.Rules.GetEnabledRules()
	if rulesErr != nil {
		slog.Error("Failed to load scoring rules for sunset cron", "component", "jobs", "error", rulesErr)
	}
	configs, listErr := reg.Integration.ListEnabled()
	if listErr != nil {
		slog.Error("Failed to list integrations for sunset cron", "component", "jobs", "error", listErr)
	}
	configTypes := make([]string, 0, len(configs))
	for _, cfg := range configs {
		configTypes = append(configTypes, cfg.Type)
	}
	var unhealthy []string
	if reg.Health != nil {
		unhealthy = reg.Health.UnhealthyTypes()
	}

	sunsetDeps := services.SunsetDeps{
		Registry:      registry,
		Deletion:      reg.Deletion,
		Engine:        reg.Engine,
		Settings:      reg.Settings,
		Preview:       reg.Preview,
		PosterOverlay: reg.PosterOverlay,
		Mapping:       reg.Mapping,
		Rules:         rules,
		EvalCtx:       engine.NewEvaluationContext(configTypes, unhealthy),
	}

	// 1. Process expired sunset items → DeletionService
	processed, sunsetErr := reg.Sunset.ProcessExpired(sunsetDeps)
	if sunsetErr != nil {
		slog.Error("Failed to process expired sunset items", "component", "jobs", "error", sunsetErr)
	} else if processed > 0 {
		slog.Info("Processed expired sunset items", "component", "jobs", "count", processed)
	}

	// 2. Rescore pending items and save those with dropped scores (if enabled)
	// Scores are only comparable to those at admit with the same inputs. If one
	// is missing, holds could be saved by mistake, so wait for the next run.
	scoringErr := errors.Join(prefsErr, weightsErr, rulesErr, listErr)
	if scoringErr == nil && prefs.SunsetRescoreEnabled {
		rescored, rescoreErr := reg.Sunset.RescoreAndSave(sunsetDeps, prefs, weights)
		if rescoreErr != nil {
			slog.Error("Failed to rescore sunset items", "component", "jobs", "error", rescoreErr)
		} else if rescored > 0 {
			slog.Info("Sunset items saved by popular demand", "component", "jobs", "count", rescored)
		}
	}

	// 3. Cleanup saved items whose marker duration has expired
	cleaned, cleanErr := reg.Sunset.CleanupSaved(sunsetDeps)
	if cleanErr != nil {
		slog.Error("Failed to cleanup saved sunset items", "component", "jobs", "error", cleanErr)
	} else if cleaned > 0 {
		slog.Info("Cleaned up expired saved sunset markers", "component", "jobs", "count", cleaned)
	}

	// 4. Update poster overlays (if enabled and service is available)
	if reg.PosterOverlay != nil {
		if prefsErr == nil && prefs.PosterOverlayStyle != "off" {
			if _, overlayErr := reg.PosterOverlay.UpdateAll(reg.Sunset, prefs.PosterOverlayStyle, services.PosterDeps{
				Registry: registry,
				Mapping:  reg.Mapping,
			}); overlayErr != nil {
				slog.Error("Failed to update poster overlays", "component", "jobs", "error", overlayErr)
			}
		}
	}

	// 5. Garbage collect stale media server ID mappings (Layer 3)
	if reg.Mapping != nil {
		if cleaned, gcErr := reg.Mapping.GarbageCollect(7 * 24 * time.Hour); gcErr != nil {
			slog.Error("Failed to garbage collect media server mappings",
				"component", "jobs", "error", gcErr)
		} else if cleaned > 0 {
			slog.Info("Garbage collected stale media server mappings",
				"component", "jobs", "removed", cleaned)
		}
	}
}

// Start creates and starts the background cron scheduler for time-series rollup and pruning jobs.
func Start(reg *services.Registry) *cron.Cron {
	c := cron.New()

	// 1. Rollup "raw" to "hourly" every hour at minute 0.
	// Uses persisted checkpoints so rollups are idempotent and delay-tolerant.
	_, err := c.AddFunc("@hourly", wrapJob("hourly_rollup", func() {
		slog.Info("Running hourly rollup", "component", "jobs")
		rollup(reg, "raw", "hourly", time.Hour)
		// Keep raw data for 2 hours (enough for real-time zooming)
		if _, pruneErr := reg.Metrics.PruneHistory("raw", time.Now().Add(-2*time.Hour)); pruneErr != nil {
			slog.Error("Failed to prune raw history", "component", "jobs", "error", pruneErr)
		}
	}))
	if err != nil {
		slog.Error("Failed to add hourly cron", "component", "jobs", "operation", "add_cron", "error", err)
	}

	// 2. Rollup "hourly" to "daily" every day at midnight.
	_, err = c.AddFunc("@daily", wrapJob("daily_rollup", func() {
		slog.Info("Running daily rollup", "component", "jobs")
		rollup(reg, "hourly", "daily", 24*time.Hour)
		// Keep hourly snapshots for 7 days
		if _, pruneErr := reg.Metrics.PruneHistory("hourly", time.Now().Add(-7*24*time.Hour)); pruneErr != nil {
			slog.Error("Failed to prune hourly history", "component", "jobs", "error", pruneErr)
		}
	}))
	if err != nil {
		slog.Error("Failed to add daily cron", "component", "jobs", "operation", "add_cron", "error", err)
	}

	// 3. Rollup "daily" to "weekly" every week on Sunday at midnight.
	_, err = c.AddFunc("@weekly", wrapJob("weekly_rollup", func() {
		slog.Info("Running weekly rollup", "component", "jobs")
		rollup(reg, "daily", "weekly", 24*time.Hour)
		// Keep daily snapshots for 30 days
		if _, pruneErr := reg.Metrics.PruneHistory("daily", time.Now().Add(-30*24*time.Hour)); pruneErr != nil {
			slog.Error("Failed to prune daily history", "component", "jobs", "error", pruneErr)
		}
	}))
	if err != nil {
		slog.Error("Failed to add weekly cron", "component", "jobs", "operation", "add_cron", "error", err)
	}

	// 4. Prune "weekly" data older than 1 year
	_, err = c.AddFunc("@monthly", wrapJob("monthly_prune", func() {
		slog.Info("Running pruning of old data", "component", "jobs")
		if _, pruneErr := reg.Metrics.PruneHistory("weekly", time.Now().Add(-365*24*time.Hour)); pruneErr != nil {
			slog.Error("Failed to prune weekly history", "component", "jobs", "error", pruneErr)
		}
	}))
	if err != nil {
		slog.Error("Failed to add monthly cron", "component", "jobs", "operation", "add_cron", "error", err)
	}

	// 5. Prune old engine run stats — keep the last 1000 rows
	_, err = c.AddFunc("@daily", wrapJob("engine_stats_prune", func() {
		if deleted, pruneErr := reg.Engine.PruneOldStats(1000); pruneErr != nil {
			slog.Error("Failed to prune engine run stats", "component", "jobs", "error", pruneErr)
		} else if deleted > 0 {
			slog.Info("Pruned old engine run stats", "component", "jobs", "deleted", deleted, "kept", 1000)
		}
	}))
	if err != nil {
		slog.Error("Failed to add engine stats cleanup cron", "component", "jobs", "operation", "add_cron", "error", err)
	}

	// 6. Prune old activity events — fixed 7-day retention
	_, err = c.AddFunc("@daily", wrapJob("activity_prune", func() {
		if deleted, pruneErr := reg.Settings.PruneOldActivities(7); pruneErr != nil {
			slog.Error("Failed to prune activity events", "component", "jobs", "error", pruneErr)
		} else if deleted > 0 {
			slog.Info("Pruned old activity events", "component", "jobs", "deleted", deleted, "retention", "7 days")
		}
	}))
	if err != nil {
		slog.Error("Failed to add activity events cleanup cron", "component", "jobs", "operation", "add_cron", "error", err)
	}

	// 7. Prune old audit log entries — uses audit log retention setting
	_, err = c.AddFunc("@daily", wrapJob("audit_log_prune", func() {
		prefs, prefsErr := reg.Settings.GetPreferences()
		if prefsErr != nil {
			slog.Error("Failed to fetch preferences for audit log cleanup", "component", "jobs", "error", prefsErr)
			return
		}
		if deleted, pruneErr := reg.AuditLog.PruneOlderThan(prefs.AuditLogRetentionDays); pruneErr != nil {
			slog.Error("Failed to prune audit log", "component", "jobs", "error", pruneErr)
		} else if deleted > 0 {
			slog.Info("Pruned old audit log entries", "component", "jobs", "deleted", deleted, "retentionDays", prefs.AuditLogRetentionDays)
		}
	}))
	if err != nil {
		slog.Error("Failed to add audit log cleanup cron", "component", "jobs", "operation", "add_cron", "error", err)
	}

	// Job 8: Daily database backup — VACUUM INTO with rotation
	_, err = c.AddFunc("@daily", wrapJob("database_backup", func() {
		if backupErr := reg.DatabaseBackup.RunScheduledBackup(); backupErr != nil {
			slog.Error("Scheduled database backup failed", "component", "jobs", "error", backupErr)
		}
	}))
	if err != nil {
		slog.Error("Failed to add database backup cron", "component", "jobs", "operation", "add_cron", "error", err)
	}

	// Job 9: Daily sunset processing — expire countdowns, rescore, cleanup saved, update poster overlays.
	_, err = c.AddFunc("@daily", wrapJob("sunset", func() { processSunset(reg) }))
	if err != nil {
		slog.Error("Failed to add sunset expiry cron", "component", "jobs", "operation", "add_cron", "error", err)
	}

	c.Start()
	slog.Info("Cron jobs started successfully", "component", "jobs")
	return c
}
