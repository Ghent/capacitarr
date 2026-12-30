package services

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"capacitarr/internal/db"
	"capacitarr/internal/events"
	"capacitarr/internal/integrations"
)

// ErrInvalidDiskChoice is returned when an answer to which disks the integrations
// use is incomplete or makes no sense.
var ErrInvalidDiskChoice = errors.New("invalid disk choice")

// DiskChoices returns every answer of the user, including those for integrations
// that are offline or disabled.
func (s *DiskGroupService) DiskChoices() (db.DiskChoices, error) {
	return loadDiskChoices(s.db)
}

func loadDiskChoices(tx *gorm.DB) (db.DiskChoices, error) {
	var rows []db.DiskChoice
	if err := tx.Where("disk_number > 0").Find(&rows).Error; err != nil {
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
// said which disk each of its integrations uses. It does nothing if the user has
// answered since the readings were taken.
func (s *DiskGroupService) RequestDiskChoice(group *db.DiskGroup, readings map[uint]integrations.DiskSpace) error {
	needed := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		choices, err := loadDiskChoices(tx)
		if err != nil {
			return err
		}
		if needed = NeedsDiskChoice(group.DiskID(), readings, choices); !needed {
			return nil
		}
		for id := range readings {
			if _, err := addUndecided(tx, group.MountPath, id); err != nil {
				return err
			}
		}
		return tx.Model(&db.DiskGroup{}).Where("id = ?", group.ID).Update("awaiting_disk_choice", true).Error
	})
	if err != nil {
		return fmt.Errorf("failed to pause disk group %d: %w", group.ID, err)
	}
	if needed {
		slog.Warn("Paused cleanup, because the integrations on a disk report different numbers",
			"component", "diskgroup_service", "id", group.ID, "mount", group.MountPath)
		s.bus.Publish(events.DiskChoiceNeededEvent{DiskGroupID: group.ID, MountPath: group.MountPath})
	}
	return nil
}

// RequestDiskFor asks the user which disk a new integration uses at a path that has
// several. It asks once. Until then, nothing is deleted for that integration.
func (s *DiskGroupService) RequestDiskFor(mountPath string, integrationID uint) error {
	added, err := addUndecided(s.db, mountPath, integrationID)
	if err != nil || !added {
		return err
	}
	var config db.IntegrationConfig
	if err := s.db.First(&config, integrationID).Error; err != nil {
		return fmt.Errorf("failed to load integration %d: %w", integrationID, err)
	}
	s.bus.Publish(events.DiskChoiceNeededEvent{MountPath: mountPath, IntegrationName: config.Name})
	return nil
}

// addUndecided remembers that an integration uses a path, unless it has a row there.
func addUndecided(tx *gorm.DB, mountPath string, integrationID uint) (added bool, err error) {
	row := db.DiskChoice{MountPath: mountPath, IntegrationID: integrationID}
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if result.Error != nil {
		return false, fmt.Errorf("failed to add integration %d at %q: %w", integrationID, mountPath, result.Error)
	}
	return result.RowsAffected > 0, nil
}

// DiskUser is an integration that uses a mount path, and the disk it uses there.
type DiskUser struct {
	IntegrationID uint   `json:"integrationId"`
	Name          string `json:"name"`
	Type          string `json:"type"`
	DiskNumber    int    `json:"diskNumber"` // 0 while it is unknown
	Confirmed     bool   `json:"confirmed"`  // Whether the user chose it
}

// ListDiskUsers returns the integrations at the mount path of a disk group. That
// includes the integrations on other disks at that path, and offline ones.
func (s *DiskGroupService) ListDiskUsers(groupID uint) ([]DiskUser, error) {
	group, err := loadDiskGroup(s.db, groupID)
	if err != nil {
		return nil, err
	}
	return diskUsersAt(s.db, group.MountPath)
}

func diskUsersAt(tx *gorm.DB, mountPath string) ([]DiskUser, error) {
	choices, err := loadDiskChoices(tx)
	if err != nil {
		return nil, err
	}
	var configs []db.IntegrationConfig
	if err := tx.Where(`id IN (SELECT integration_id FROM disk_choices WHERE mount_path = ?)
		OR id IN (SELECT l.integration_id FROM disk_group_integrations AS l
			JOIN disk_groups AS g ON g.id = l.disk_group_id WHERE g.mount_path = ?)`, mountPath, mountPath).
		Order("id").Find(&configs).Error; err != nil {
		return nil, fmt.Errorf("failed to list the integrations at %q: %w", mountPath, err)
	}
	users := make([]DiskUser, len(configs))
	for i, c := range configs {
		number, _ := choices.NumberFor(mountPath, c.ID)
		_, confirmed := choices[mountPath][c.ID]
		users[i] = DiskUser{IntegrationID: c.ID, Name: c.Name, Type: c.Type, DiskNumber: number, Confirmed: confirmed}
	}
	return users, nil
}

// undecidedByPath returns the integrations that have no disk yet, at paths with
// several disks.
func (s *DiskGroupService) undecidedByPath() (map[string][]IntegrationInfo, error) {
	choices, err := loadDiskChoices(s.db)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		MountPath string
		ID        uint
		Name      string
		Type      string
	}
	if err := s.db.Table("disk_choices AS c").Select("c.mount_path, i.id, i.name, i.type").
		Joins("JOIN integration_configs AS i ON i.id = c.integration_id").
		Where("c.disk_number = 0").Order("i.id").Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("failed to list integrations without a disk: %w", err)
	}
	undecided := make(map[string][]IntegrationInfo)
	for _, r := range rows {
		if _, known := choices.NumberFor(r.MountPath, r.ID); !known {
			undecided[r.MountPath] = append(undecided[r.MountPath], IntegrationInfo{ID: r.ID, Name: r.Name, Type: r.Type})
		}
	}
	return undecided, nil
}

// diskChange is what an answer changes about the disk groups at one path.
type diskChange struct {
	mountPath string
	touched   []db.DiskGroup // Groups with other integrations than before, as they were
	emptied   []uint         // IDs of the touched groups that no integration uses now
}

// ChooseDisks stores which disk each integration uses at the mount path of a disk
// group, and ends the pause there. disks maps every integration at that path to a
// disk number. Integrations with the same number share a disk.
//
// A disk whose integrations change goes to dry-run and loses its custom size and
// its queued items, because all of that was meant for the old combination. A new
// disk copies the thresholds of the given group.
func (s *DiskGroupService) ChooseDisks(groupID uint, disks map[uint]int) error {
	var change diskChange
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		change, err = applyDiskChoices(tx, groupID, disks)
		return err
	})
	if err != nil {
		return err
	}

	s.finishDiskChange(change)

	// Measure the disks and evaluate them right away.
	if s.engine != nil {
		status := s.engine.TriggerRun()
		slog.Info("Disk choice triggered an engine run",
			"component", "diskgroup_service", "mount", change.mountPath, "status", status)
	}
	return nil
}

// finishDiskChange does what must wait until the change is committed.
func (s *DiskGroupService) finishDiskChange(change diskChange) {
	for _, group := range change.touched {
		// A group with leftovers is kept, so that they can still be cleaned up. It
		// becomes stale, because no integration uses it.
		if dropped := s.dropQueues(group); dropped && slices.Contains(change.emptied, group.ID) {
			s.removeEmptied(group)
		}
		if group.Mode != db.ModeDryRun {
			s.bus.Publish(events.DiskGroupModeChangedEvent{
				DiskGroupID: group.ID, MountPath: group.DiskID().String(), OldMode: group.Mode, NewMode: db.ModeDryRun,
			})
		}
	}
	s.bus.Publish(events.DiskChoicesSavedEvent{MountPath: change.mountPath, Changed: len(change.touched) > 0})
}

// RestoreDisks stores the disk of every integration at a path from a backup, with
// the same consequences as ChooseDisks. The path must have a disk group. Call the
// returned function after tx is committed.
func (s *DiskGroupService) RestoreDisks(tx *gorm.DB, mountPath string, disks map[uint]int) (after func(), err error) {
	for id := range disks {
		if _, err := addUndecided(tx, mountPath, id); err != nil {
			return nil, err
		}
	}
	users, err := diskUsersAt(tx, mountPath)
	if err != nil {
		return nil, err
	}
	for _, u := range users {
		if disks[u.IntegrationID] < 1 {
			return nil, fmt.Errorf("%w: no disk for %s at %q", ErrInvalidDiskChoice, u.Name, mountPath)
		}
	}
	var template db.DiskGroup
	if err := tx.Where("mount_path = ?", mountPath).Order("disk_number").First(&template).Error; err != nil {
		return nil, fmt.Errorf("failed to load the disk group at %q: %w", mountPath, err)
	}
	change, err := moveDisks(tx, template, users, disks)
	if err != nil {
		return nil, err
	}
	return func() { s.finishDiskChange(change) }, nil
}

// AskForDisks pauses automatic cleanup at a path until the user has chosen the disks,
// because a backup has several there that cannot be matched. Call the returned
// function after tx is committed.
func (s *DiskGroupService) AskForDisks(tx *gorm.DB, mountPath string) (after func(), err error) {
	users, err := diskUsersAt(tx, mountPath)
	if err != nil {
		return nil, err
	}
	for _, u := range users {
		if _, err := addUndecided(tx, mountPath, u.IntegrationID); err != nil {
			return nil, err
		}
	}
	var group db.DiskGroup
	if err := tx.Where("mount_path = ?", mountPath).Order("disk_number").First(&group).Error; err != nil {
		return nil, fmt.Errorf("failed to load the disk group at %q: %w", mountPath, err)
	}
	if err := tx.Model(&db.DiskGroup{}).Where("mount_path = ?", mountPath).Update("awaiting_disk_choice", true).Error; err != nil {
		return nil, fmt.Errorf("failed to pause %q: %w", mountPath, err)
	}
	return func() {
		s.bus.Publish(events.DiskChoiceNeededEvent{DiskGroupID: group.ID, MountPath: mountPath})
	}, nil
}

func applyDiskChoices(tx *gorm.DB, groupID uint, disks map[uint]int) (diskChange, error) {
	template, err := loadDiskGroup(tx, groupID)
	if err != nil {
		return diskChange{}, err
	}
	users, err := diskUsersAt(tx, template.MountPath)
	if err != nil {
		return diskChange{}, err
	}
	disks, err = checkDiskChoice(users, disks)
	if err != nil {
		return diskChange{}, err
	}
	return moveDisks(tx, *template, users, disks)
}

// moveDisks puts every integration at a path on its disk. New disks copy the
// thresholds of the template.
func moveDisks(tx *gorm.DB, template db.DiskGroup, users []DiskUser, disks map[uint]int) (diskChange, error) {
	path := template.MountPath
	change := diskChange{mountPath: path}
	var groups []db.DiskGroup
	if err := tx.Where("mount_path = ?", path).Order("disk_number").Find(&groups).Error; err != nil {
		return change, fmt.Errorf("failed to load the disk groups at %q: %w", path, err)
	}

	before, after := make(map[int][]uint), make(map[int][]uint)
	for _, u := range users {
		if u.DiskNumber != 0 {
			before[u.DiskNumber] = append(before[u.DiskNumber], u.IntegrationID)
		}
		after[disks[u.IntegrationID]] = append(after[disks[u.IntegrationID]], u.IntegrationID)
	}

	groupIDs := make(map[int]uint, len(groups))
	for _, g := range groups {
		groupIDs[g.DiskNumber] = g.ID
		if slices.Equal(before[g.DiskNumber], after[g.DiskNumber]) {
			continue
		}
		change.touched = append(change.touched, g)
		if len(after[g.DiskNumber]) == 0 {
			change.emptied = append(change.emptied, g.ID)
		}
		if err := tx.Model(&db.DiskGroup{}).Where("id = ?", g.ID).Updates(map[string]any{
			"mode":                 db.ModeDryRun,
			"sunset_pct":           gorm.Expr("NULL"),
			"total_bytes_override": gorm.Expr("NULL"),
		}).Error; err != nil {
			return change, fmt.Errorf("failed to reset disk group %d: %w", g.ID, err)
		}
	}
	for number := range after {
		if _, exists := groupIDs[number]; exists {
			continue
		}
		created := db.DiskGroup{
			MountPath: path, DiskNumber: number, Mode: db.ModeDryRun,
			ThresholdPct: template.ThresholdPct, TargetPct: template.TargetPct,
		}
		if err := tx.Create(&created).Error; err != nil {
			return change, fmt.Errorf("failed to create disk %d at %q: %w", number, path, err)
		}
		groupIDs[number] = created.ID
	}

	for _, u := range users {
		if err := moveToGroup(tx, u.IntegrationID, path, groupIDs[disks[u.IntegrationID]]); err != nil {
			return change, err
		}
	}
	if err := saveDiskChoices(tx, path, disks); err != nil {
		return change, err
	}
	if err := tx.Model(&db.DiskGroup{}).Where("mount_path = ?", path).Update("awaiting_disk_choice", false).Error; err != nil {
		return change, fmt.Errorf("failed to end the pause at %q: %w", path, err)
	}
	return change, nil
}

// dropQueues cancels everything that is queued for a group whose integrations
// changed: sunset holds, queued deletions, and the engine's approval items.
func (s *DiskGroupService) dropQueues(group db.DiskGroup) (ok bool) {
	ok = true
	if s.sunsetExiter != nil {
		if _, err := s.sunsetExiter.Exit(group.ID); err != nil {
			slog.Error("Failed to cancel sunset holds after a disk choice",
				"component", "diskgroup_service", "id", group.ID, "error", err)
			ok = false
		}
	}
	if s.deletionClearer != nil {
		s.deletionClearer.ClearQueueForDiskGroup(group.ID)
	}
	if s.approvalExiter != nil {
		if _, err := s.approvalExiter.Exit(group.ID); err != nil {
			slog.Error("Failed to dismiss approval items after a disk choice",
				"component", "diskgroup_service", "id", group.ID, "error", err)
			ok = false
		}
	}
	return ok
}

// removeEmptied deletes a group that no integration uses anymore.
func (s *DiskGroupService) removeEmptied(group db.DiskGroup) {
	if s.approvalExiter != nil {
		if _, err := s.approvalExiter.DismissAllForDiskGroup(group.ID); err != nil {
			slog.Error("Failed to remove an unused disk group, it will become stale instead",
				"component", "diskgroup_service", "id", group.ID, "error", err)
			return
		}
	}
	if err := s.db.Delete(&db.DiskGroup{}, group.ID).Error; err != nil {
		slog.Error("Failed to remove an unused disk group, it will become stale instead",
			"component", "diskgroup_service", "id", group.ID, "error", err)
	}
}

// checkDiskChoice requires a disk for every integration at the path, because one
// without a disk would silently be left out. If all share a disk, that is disk 1.
func checkDiskChoice(users []DiskUser, disks map[uint]int) (map[uint]int, error) {
	if len(disks) != len(users) {
		return nil, fmt.Errorf("%w: choose a disk for each of the %d apps", ErrInvalidDiskChoice, len(users))
	}
	numbers := make(map[int]bool)
	for _, u := range users {
		number, ok := disks[u.IntegrationID]
		if !ok {
			return nil, fmt.Errorf("%w: choose a disk for %s", ErrInvalidDiskChoice, u.Name)
		}
		if number < 1 || number > len(users) {
			return nil, fmt.Errorf("%w: the disk of %s must be between 1 and %d", ErrInvalidDiskChoice, u.Name, len(users))
		}
		numbers[number] = true
	}
	checked := maps.Clone(disks)
	if len(numbers) == 1 {
		for id := range checked {
			checked[id] = 1
		}
	}
	return checked, nil
}

// moveToGroup makes a group the only one at its path that an integration is linked
// to. The user's own requests and snoozes move along. Approved ones become pending
// again, because dropQueues cancels their deletion. The engine's items stay behind
// for dropQueues.
func moveToGroup(tx *gorm.DB, integrationID uint, mountPath string, groupID uint) error {
	const atPath = "integration_id = ? AND disk_group_id IN (SELECT id FROM disk_groups WHERE mount_path = ?)"
	kept := func() *gorm.DB {
		return tx.Model(&db.ApprovalQueueItem{}).Where(atPath, integrationID, mountPath).
			Where("disk_group_id <> ?", groupID).
			Where("user_initiated OR snoozed_until > ?", time.Now().UTC())
	}
	if err := kept().Where("status = ?", db.StatusApproved).Update("status", db.StatusPending).Error; err != nil {
		return fmt.Errorf("failed to reset the approvals of integration %d: %w", integrationID, err)
	}
	if err := kept().Update("disk_group_id", groupID).Error; err != nil {
		return fmt.Errorf("failed to move the approval items of integration %d: %w", integrationID, err)
	}
	if err := tx.Where(atPath, integrationID, mountPath).Delete(&db.DiskGroupIntegration{}).Error; err != nil {
		return fmt.Errorf("failed to unlink integration %d: %w", integrationID, err)
	}
	if err := tx.Create(&db.DiskGroupIntegration{DiskGroupID: groupID, IntegrationID: integrationID}).Error; err != nil {
		return fmt.Errorf("failed to link integration %d to disk group %d: %w", integrationID, groupID, err)
	}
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
