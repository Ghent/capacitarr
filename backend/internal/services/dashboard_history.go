package services

import (
	"fmt"
	"slices"
	"time"

	"capacitarr/internal/db"
)

// DashboardHistoryDays is how long engine runs, daily disk usage, and deletion
// records are kept, and so the longest range of the dashboard charts.
//
// The charts themselves are held back until 5.0. Nothing else uses this data yet, but it
// is collected already, so that the charts open with history.
const DashboardHistoryDays = 90

// DashboardHistory is the data of the dashboard charts, reduced to a number of
// points that a browser can draw quickly.
type DashboardHistory struct {
	Disks    []DiskUsageHistory `json:"disks"`
	Cleanups []CleanupPoint     `json:"cleanups"`
	Runs     RunDurationHistory `json:"runs"`
}

// DiskUsageHistory is how full one disk group was over time.
type DiskUsageHistory struct {
	DiskGroupID uint             `json:"diskGroupId"`
	Points      []DiskUsagePoint `json:"points"`
}

// DiskUsagePoint is a measurement, or the average of an hour, day, or week.
type DiskUsagePoint struct {
	Timestamp  time.Time `json:"timestamp"`
	UsedBytes  int64     `json:"usedBytes"`
	TotalBytes int64     `json:"totalBytes"`
}

// CleanupPoint sums up what was deleted from a disk group around a time.
type CleanupPoint struct {
	DiskGroupID uint      `json:"diskGroupId"`
	Timestamp   time.Time `json:"timestamp"`
	Deleted     int       `json:"deleted"`
	FreedBytes  int64     `json:"freedBytes"`
}

// RunDurationHistory is how long engine runs took to check the media. It does not
// include the deletions.
type RunDurationHistory struct {
	Points []RunDurationPoint `json:"points"`
	// TypicalMs is the median, so that a few unusual runs do not change it.
	TypicalMs int64 `json:"typicalMs"`
	SlowestMs int64 `json:"slowestMs"`
}

// RunDurationPoint is one run, or the slowest of several runs.
type RunDurationPoint struct {
	Timestamp  time.Time `json:"timestamp"`
	DurationMs int64     `json:"durationMs"`
}

// GetDashboardHistory returns the chart data since the given duration ago.
func (s *MetricsService) GetDashboardHistory(since time.Duration) (*DashboardHistory, error) {
	cutoff := time.Now().UTC().Add(-since)
	bucket := historyBucket(since)

	disks, err := s.diskUsageSince(cutoff)
	if err != nil {
		return nil, err
	}
	cleanups, err := s.cleanupsSince(cutoff, bucket)
	if err != nil {
		return nil, err
	}
	runs, err := s.runDurationsSince(cutoff, bucket)
	if err != nil {
		return nil, err
	}
	return &DashboardHistory{Disks: disks, Cleanups: cleanups, Runs: runs}, nil
}

// historyBucket returns the period to combine into one point, or 0 to keep them all.
func historyBucket(since time.Duration) time.Duration {
	const day = 24 * time.Hour
	switch {
	case since <= day:
		return 0
	case since <= 7*day:
		return time.Hour
	case since <= 30*day:
		return 4 * time.Hour
	default:
		return 12 * time.Hour
	}
}

// diskUsageSince returns the most detailed usage that is still stored for each time.
// Coarser averages only fill the time before the finer ones begin.
func (s *MetricsService) diskUsageSince(cutoff time.Time) ([]DiskUsageHistory, error) {
	var rows []db.LibraryHistory
	if err := s.db.Where("timestamp >= ? AND disk_group_id IS NOT NULL", cutoff).
		Order("timestamp ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("failed to query disk usage history: %w", err)
	}

	type key struct {
		disk       uint
		resolution string
	}
	byResolution := make(map[key][]DiskUsagePoint)
	var diskIDs []uint
	for _, r := range rows {
		k := key{*r.DiskGroupID, r.Resolution}
		byResolution[k] = append(byResolution[k], DiskUsagePoint{r.Timestamp, r.UsedCapacity, r.TotalCapacity})
		if !slices.Contains(diskIDs, k.disk) {
			diskIDs = append(diskIDs, k.disk)
		}
	}
	slices.Sort(diskIDs)

	disks := make([]DiskUsageHistory, 0, len(diskIDs))
	for _, id := range diskIDs {
		var points []DiskUsagePoint
		for _, resolution := range []string{"raw", "hourly", "daily", "weekly"} {
			older := byResolution[key{id, resolution}]
			if len(points) > 0 {
				start := points[0].Timestamp
				end := slices.IndexFunc(older, func(p DiskUsagePoint) bool { return !p.Timestamp.Before(start) })
				if end >= 0 {
					older = older[:end]
				}
			}
			points = slices.Concat(older, points)
		}
		disks = append(disks, DiskUsageHistory{DiskGroupID: id, Points: points})
	}
	return disks, nil
}

func (s *MetricsService) cleanupsSince(cutoff time.Time, bucket time.Duration) ([]CleanupPoint, error) {
	var rows []db.DeletionRecord
	if err := s.db.Where("deleted_at >= ?", cutoff).Order("deleted_at ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("failed to query deletions for the dashboard: %w", err)
	}

	// Short ranges still combine the deletions of one cleanup.
	bucket = max(bucket, 5*time.Minute)
	type key struct {
		disk  uint
		start time.Time
	}
	index := make(map[key]int)
	cleanups := make([]CleanupPoint, 0)
	for _, r := range rows {
		k := key{r.DiskGroupID, r.DeletedAt.UTC().Truncate(bucket)}
		i, ok := index[k]
		if !ok {
			i = len(cleanups)
			index[k] = i
			cleanups = append(cleanups, CleanupPoint{DiskGroupID: k.disk, Timestamp: r.DeletedAt})
		}
		cleanups[i].Deleted++
		cleanups[i].FreedBytes += r.SizeBytes
	}
	return cleanups, nil
}

func (s *MetricsService) runDurationsSince(cutoff time.Time, bucket time.Duration) (RunDurationHistory, error) {
	history := RunDurationHistory{Points: make([]RunDurationPoint, 0)}
	var runs []db.EngineRunStats
	if err := s.db.Select("run_at", "duration_ms").
		Where("run_at >= ? AND completed_at IS NOT NULL", cutoff).
		Order("run_at ASC").Find(&runs).Error; err != nil {
		return history, fmt.Errorf("failed to query engine run durations: %w", err)
	}
	if len(runs) == 0 {
		return history, nil
	}

	durations := make([]int64, len(runs))
	var current time.Time
	for i, r := range runs {
		durations[i] = r.DurationMs
		point := RunDurationPoint{r.RunAt, r.DurationMs}
		start := r.RunAt.UTC().Truncate(bucket)
		if bucket == 0 || i == 0 || !start.Equal(current) {
			history.Points = append(history.Points, point)
			current = start
		} else if last := len(history.Points) - 1; r.DurationMs > history.Points[last].DurationMs {
			history.Points[last] = point // Keep the spikes
		}
	}
	slices.Sort(durations)
	history.TypicalMs = durations[len(durations)/2]
	history.SlowestMs = durations[len(durations)-1]
	return history, nil
}

// PruneDeletionRecords deletes the records older than the given number of days.
func (s *MetricsService) PruneDeletionRecords(days int) (int64, error) {
	result := s.db.Where("deleted_at < ?", time.Now().UTC().AddDate(0, 0, -days)).Delete(&db.DeletionRecord{})
	if result.Error != nil {
		return 0, fmt.Errorf("failed to prune deletion records: %w", result.Error)
	}
	return result.RowsAffected, nil
}
