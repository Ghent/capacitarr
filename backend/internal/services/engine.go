package services

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"gorm.io/gorm"

	"capacitarr/internal/db"
	"capacitarr/internal/events"
)

// EngineService manages engine run triggers and stats.
type EngineService struct {
	db  *gorm.DB
	bus *events.EventBus

	// Observable state
	lastEvaluated  atomic.Int64
	lastCandidates atomic.Int64
	lastProtected  atomic.Int64
	pollRunning    atomic.Bool

	deletions DeletionActivity // Wired via SetDeletions; nil means that there are none
}

// DeletionActivity reports whether deletions are waiting or running.
type DeletionActivity interface {
	Busy() bool
}

// SetDeletions wires the DeletionService, whose deletions are part of a run.
func (s *EngineService) SetDeletions(deletions DeletionActivity) { s.deletions = deletions }

// EngineStatusStarted is returned by TriggerRun when a new run is initiated.
const EngineStatusStarted = "started"

// EngineStatusAlreadyRunning is returned by TriggerRun when a run is already in progress.
const EngineStatusAlreadyRunning = "already_running"

// NewEngineService creates a new EngineService.
func NewEngineService(database *gorm.DB, bus *events.EventBus) *EngineService {
	return &EngineService{
		db:  database,
		bus: bus,
	}
}

// TriggerRun publishes a ManualRunTriggeredEvent on the EventBus to signal the
// poller to run immediately. Returns EngineStatusStarted if the event was
// published, EngineStatusAlreadyRunning if a run is already in progress.
func (s *EngineService) TriggerRun() string {
	if s.IsRunning() {
		return EngineStatusAlreadyRunning
	}

	s.bus.Publish(events.ManualRunTriggeredEvent{})
	return EngineStatusStarted
}

// BeginRun marks the engine as running, unless it already is. The caller must end the
// evaluation with SetRunning(false).
func (s *EngineService) BeginRun() bool {
	return !s.IsRunning() && s.pollRunning.CompareAndSwap(false, true)
}

// SetRunning marks the evaluation as running or not running.
func (s *EngineService) SetRunning(running bool) {
	s.pollRunning.Store(running)
}

// IsRunning reports whether a run is active. A run lasts until everything it queued is
// deleted, because the disk looks too full before that and another run would pick more
// items to free the same space. Deletions that the user asked for count for the same
// reason.
func (s *EngineService) IsRunning() bool {
	return s.pollRunning.Load() || (s.deletions != nil && s.deletions.Busy())
}

// SetLastRunStats updates the last run statistics.
func (s *EngineService) SetLastRunStats(evaluated, candidates, protected int) {
	s.lastEvaluated.Store(int64(evaluated))
	s.lastCandidates.Store(int64(candidates))
	s.lastProtected.Store(int64(protected))
}

// EngineHistoryPoint holds a single data point for the engine history sparklines.
type EngineHistoryPoint struct {
	Timestamp      time.Time `json:"timestamp"`
	Evaluated      int       `json:"evaluated"`
	Candidates     int       `json:"candidates"`
	Queued         int       `json:"queued"`
	Deleted        int       `json:"deleted"`
	FreedBytes     int64     `json:"freedBytes"`
	DurationMs     int64     `json:"durationMs"`
	DiskGroupModes string    `json:"diskGroupModes,omitempty"`
}

// CreateRunStats creates a new engine run stats entry and returns it.
func (s *EngineService) CreateRunStats() (*db.EngineRunStats, error) {
	stats := db.EngineRunStats{
		RunAt: time.Now().UTC(),
	}
	if err := s.db.Create(&stats).Error; err != nil {
		return nil, fmt.Errorf("failed to create engine run stats: %w", err)
	}
	return &stats, nil
}

// UpdateRunStats updates a run stats entry with the final evaluation results
// and sets completed_at to the current time. The freedBytes parameter records
// the total bytes that would be freed (dry-run/approval) or were queued for
// deletion (auto). In auto mode, callers should pass 0 here because
// IncrementDeletedStats() accumulates actual freed bytes per-item to avoid
// double-counting.
func (s *EngineService) UpdateRunStats(id uint, evaluated, candidates, queued int, freedBytes, durationMs int64) error {
	now := time.Now().UTC()
	result := s.db.Model(&db.EngineRunStats{}).Where("id = ?", id).Updates(map[string]any{
		"evaluated":    evaluated,
		"candidates":   candidates,
		"queued":       queued,
		"freed_bytes":  freedBytes,
		"duration_ms":  durationMs,
		"completed_at": now,
	})
	if result.Error != nil {
		return fmt.Errorf("failed to update engine run stats: %w", result.Error)
	}
	return nil
}

// SetDiskGroupModes stores the per-disk-group mode map on an engine run stats
// entry. The modes map is keyed by disk group ID. Called by the poller after
// all disk groups have been evaluated.
func (s *EngineService) SetDiskGroupModes(id uint, modes map[uint]string) error {
	if len(modes) == 0 {
		return nil
	}
	data, err := json.Marshal(modes)
	if err != nil {
		return fmt.Errorf("marshal disk group modes: %w", err)
	}
	if err := s.db.Model(&db.EngineRunStats{}).Where("id = ?", id).Update("disk_group_modes", string(data)).Error; err != nil {
		return fmt.Errorf("update disk group modes: %w", err)
	}
	return nil
}

// maxHistoryRuns limits GetHistory, because the dashboard draws every run it gets. Runs
// are stored for much longer: 90 days are about 26,000 at the default schedule.
const maxHistoryRuns = 1000

// GetHistory returns the newest engine runs within the given duration, oldest first and
// at most maxHistoryRuns. Only completed runs (completed_at IS NOT NULL) are included
// to avoid zero-value data points from in-progress or interrupted runs.
func (s *EngineService) GetHistory(since time.Duration) ([]EngineHistoryPoint, error) {
	cutoff := time.Now().UTC().Add(-since)

	var stats []db.EngineRunStats
	if err := s.db.Where("run_at >= ? AND completed_at IS NOT NULL", cutoff).
		Order("run_at DESC").Limit(maxHistoryRuns).
		Find(&stats).Error; err != nil {
		return nil, fmt.Errorf("failed to query engine history: %w", err)
	}
	slices.Reverse(stats)

	points := make([]EngineHistoryPoint, len(stats))
	for i, st := range stats {
		points[i] = EngineHistoryPoint{
			Timestamp:      st.RunAt,
			Evaluated:      st.Evaluated,
			Candidates:     st.Candidates,
			Queued:         st.Queued,
			Deleted:        st.Deleted,
			FreedBytes:     st.FreedBytes,
			DurationMs:     st.DurationMs,
			DiskGroupModes: st.DiskGroupModes,
		}
	}

	return points, nil
}

// PruneOldStats deletes engine run stats older than the given number of days.
func (s *EngineService) PruneOldStats(days int) (int64, error) {
	cutoff := time.Now().UTC().AddDate(0, 0, -days)
	result := s.db.Where("run_at < ?", cutoff).Delete(&db.EngineRunStats{})
	if result.Error != nil {
		return 0, fmt.Errorf("failed to prune engine run stats: %w", result.Error)
	}
	return result.RowsAffected, nil
}

// latestRun returns the most recent engine run, or nil if there is none.
func (s *EngineService) latestRun() (*db.EngineRunStats, error) {
	var runs []db.EngineRunStats
	if err := s.db.Order("run_at desc").Limit(1).Find(&runs).Error; err != nil {
		return nil, fmt.Errorf("failed to load the last engine run: %w", err)
	}
	if len(runs) == 0 {
		return nil, nil
	}
	return &runs[0], nil
}

// IncrementDeletedStats atomically increments the deleted counter and freed bytes
// on an engine run stats row. Used by the DeletionService after a successful deletion.
func (s *EngineService) IncrementDeletedStats(runStatsID uint, sizeBytes int64) error {
	if runStatsID == 0 {
		return nil
	}
	result := s.db.Model(&db.EngineRunStats{}).Where("id = ?", runStatsID).
		UpdateColumns(map[string]any{
			"deleted":     gorm.Expr("deleted + ?", 1),
			"freed_bytes": gorm.Expr("freed_bytes + ?", sizeBytes),
		})
	if result.Error != nil {
		return fmt.Errorf("failed to increment deleted stats: %w", result.Error)
	}
	return nil
}

// RestoreLastRunStats initializes the in-memory atomic counters from the most
// recent EngineRunStats DB row. Called once on startup so the worker stats
// panel shows the last run's results instead of zeros.
//
// Note: The Queued field is intentionally not restored here. It is consumed
// exclusively via the history sparkline API (GetHistory), not the dashboard
// header stat counters (GetStats).
func (s *EngineService) RestoreLastRunStats() {
	latest, err := s.latestRun()
	if err != nil {
		slog.Error("Failed to restore engine stats from last run", "component", "engine", "error", err)
		return
	}
	if latest == nil {
		return // No previous runs — leave at zero
	}

	s.lastEvaluated.Store(int64(latest.Evaluated))
	s.lastCandidates.Store(int64(latest.Candidates))

	slog.Info("Restored engine stats from last run",
		"component", "engine",
		"evaluated", latest.Evaluated,
		"candidates", latest.Candidates,
		"runAt", latest.RunAt.Format(time.RFC3339))
}

// GetStats returns the current engine statistics as a map.
// Keys match the frontend TypeScript WorkerStats interface.
func (s *EngineService) GetStats() map[string]any {
	stats := map[string]any{
		"isRunning":         s.IsRunning(),
		"lastRunEvaluated":  s.lastEvaluated.Load(),
		"lastRunCandidates": s.lastCandidates.Load(),
		"protectedCount":    s.lastProtected.Load(),
	}

	// Get the latest completed run from the database.
	// Use completed_at for lastRunEpoch so the UI shows when the run finished,
	// not when it started. Fall back to run_at for rows that predate the
	// completed_at column (they will have NULL completed_at).
	latest, err := s.latestRun()
	if err != nil {
		// Best effort: the counters above are still correct without it.
		slog.Error("Failed to load the last engine run", "component", "engine", "error", err)
	}
	if latest != nil {
		stats["diskGroupModes"] = latest.DiskGroupModes
		stats["lastRunFreedBytes"] = latest.FreedBytes
		if latest.CompletedAt != nil {
			stats["lastRunEpoch"] = latest.CompletedAt.Unix()
		} else {
			stats["lastRunEpoch"] = latest.RunAt.Unix()
		}
	}

	return stats
}
