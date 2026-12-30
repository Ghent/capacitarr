package services

import (
	"fmt"
	"log/slog"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"capacitarr/internal/db"
	"capacitarr/internal/events"
	"capacitarr/internal/integrations"
)

// DiskChoices returns every stored choice, including those of integrations that
// are offline or disabled.
func (s *DiskGroupService) DiskChoices() (db.DiskChoices, error) {
	var rows []db.DiskChoice
	if err := s.db.Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("failed to load disk choices: %w", err)
	}
	choices := make(db.DiskChoices)
	for _, r := range rows {
		if choices[r.MountPath] == nil {
			choices[r.MountPath] = make(map[uint]int)
		}
		choices[r.MountPath][r.IntegrationID] = r.DiskNumber
	}
	return choices, nil
}

// NeedsDiskChoice reports whether the integrations that use a disk may really be on
// different ones: two of them report different numbers, and the user has not
// confirmed for both that they share it.
func NeedsDiskChoice(disk db.DiskID, readings map[uint]integrations.DiskSpace, choices db.DiskChoices) bool {
	confirmed := choices[disk.MountPath]
	for a, first := range readings {
		for b, second := range readings {
			_, aConfirmed := confirmed[a]
			_, bConfirmed := confirmed[b]
			if a < b && (!aConfirmed || !bConfirmed) && readingsDiffer(first, second) {
				return true
			}
		}
	}
	return false
}

// readingsDiffer reports whether total or free space are more than 1% of the disk's
// size apart. Smaller differences occur on one disk, because the integrations are
// not asked at the same moment. A total of 0 means that the size is unknown.
func readingsDiffer(a, b integrations.DiskSpace) bool {
	if a.TotalBytes <= 0 || b.TotalBytes <= 0 {
		return false
	}
	limit := max(a.TotalBytes, b.TotalBytes) / 100
	apart := func(x, y int64) bool { return max(x, y)-min(x, y) > limit }
	return apart(a.TotalBytes, b.TotalBytes) || apart(a.FreeBytes, b.FreeBytes)
}

// RequestDiskChoice pauses automatic cleanup of a disk group until the user has
// said which disk each of its integrations uses.
func (s *DiskGroupService) RequestDiskChoice(group *db.DiskGroup) error {
	if err := s.db.Model(&db.DiskGroup{}).Where("id = ?", group.ID).Update("awaiting_disk_choice", true).Error; err != nil {
		return fmt.Errorf("failed to pause disk group %d: %w", group.ID, err)
	}
	slog.Warn("Paused cleanup, because the integrations on a disk report different numbers",
		"component", "diskgroup_service", "id", group.ID, "mount", group.MountPath)
	s.bus.Publish(events.DiskChoiceNeededEvent{DiskGroupID: group.ID, MountPath: group.MountPath})
	return nil
}

// saveDiskChoices stores the disk number of each given integration at a path.
// Choices of other integrations stay, because they may only be offline. It does
// not touch the disk groups or their queues, so the caller must do that in tx.
func saveDiskChoices(tx *gorm.DB, mountPath string, disks map[uint]int) error {
	rows := make([]db.DiskChoice, 0, len(disks))
	for integrationID, number := range disks {
		if number < 1 {
			return fmt.Errorf("invalid disk number %d for integration %d", number, integrationID)
		}
		rows = append(rows, db.DiskChoice{MountPath: mountPath, IntegrationID: integrationID, DiskNumber: number})
	}
	if len(rows) == 0 {
		return nil
	}
	if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&rows).Error; err != nil {
		return fmt.Errorf("failed to save disk choices for %q: %w", mountPath, err)
	}
	return nil
}
