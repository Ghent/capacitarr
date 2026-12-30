package services

import (
	"fmt"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"capacitarr/internal/db"
)

// DiskChoices maps a mount path to the disk number that the user chose for each
// integration. Integrations without a choice are missing.
type DiskChoices map[string]map[uint]int

// DiskChoices returns every stored choice, including those of integrations that
// are offline or disabled.
func (s *DiskGroupService) DiskChoices() (DiskChoices, error) {
	var rows []db.DiskChoice
	if err := s.db.Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("failed to load disk choices: %w", err)
	}
	choices := make(DiskChoices)
	for _, r := range rows {
		if choices[r.MountPath] == nil {
			choices[r.MountPath] = make(map[uint]int)
		}
		choices[r.MountPath][r.IntegrationID] = r.DiskNumber
	}
	return choices, nil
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
