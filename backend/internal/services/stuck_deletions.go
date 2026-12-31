package services

import (
	"fmt"
	"log/slog"
	"slices"
	"sync"

	"capacitarr/internal/db"
	"capacitarr/internal/events"
)

// stuckDeletions holds the deletions that no app has confirmed. It is deliberately
// not stored: after a restart, the first run decides from current data.
type stuckDeletions struct {
	mu     sync.Mutex
	lastID uint
	list   []db.StuckDeletion
}

// of returns the unconfirmed deletions of a disk group, or nil.
func (d *stuckDeletions) of(groupID uint) []db.StuckDeletion {
	var found []db.StuckDeletion
	for _, stuck := range d.all() {
		if stuck.DiskGroupID == groupID {
			found = append(found, stuck)
		}
	}
	return found
}

func (d *stuckDeletions) all() []db.StuckDeletion {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.list)
}

func (d *stuckDeletions) add(stuck db.StuckDeletion) uint {
	d.mu.Lock()
	defer d.mu.Unlock()
	// The user may have tried to delete the same item before.
	d.list = slices.DeleteFunc(d.list, func(old db.StuckDeletion) bool {
		return old.DiskGroupID == stuck.DiskGroupID && old.IntegrationID == stuck.IntegrationID && old.ExternalID == stuck.ExternalID
	})
	d.lastID++
	stuck.ID = d.lastID
	d.list = append(d.list, stuck)
	return stuck.ID
}

func (d *stuckDeletions) remove(match func(db.StuckDeletion) bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.list = slices.DeleteFunc(d.list, match)
}

// PauseForStuckDeletion pauses cleanup of a disk group, because an app does not
// confirm a deletion there. It may still be deleting, so the disk may look fuller
// than it is about to be.
func (s *DiskGroupService) PauseForStuckDeletion(stuck db.StuckDeletion) (id uint) {
	id = s.stuck.add(stuck)

	path := fmt.Sprintf("disk group %d", stuck.DiskGroupID)
	if group, err := s.GetByID(stuck.DiskGroupID); err == nil {
		path = group.DiskID().String()
	}
	slog.Warn("Paused cleanup, because a deletion was not confirmed", "component", "diskgroup_service",
		"id", stuck.DiskGroupID, "mount", path, "media", stuck.MediaName)
	s.bus.Publish(events.DeletionStuckEvent{DiskGroupID: stuck.DiskGroupID, MountPath: path, MediaName: stuck.MediaName})
	return id
}

// ListStuckDeletions returns the deletions that no app has confirmed yet.
func (s *DiskGroupService) ListStuckDeletions() []db.StuckDeletion { return s.stuck.all() }

// EndStuckDeletion removes a deletion that is settled. Cleanup of the disk group
// continues if it was the last one.
func (s *DiskGroupService) EndStuckDeletion(stuck db.StuckDeletion) {
	s.stuck.remove(func(d db.StuckDeletion) bool { return d.ID == stuck.ID })
	// The group may have been removed.
	if group, err := s.GetByID(stuck.DiskGroupID); err == nil {
		s.publishResumed(*group)
	}
}

// ResumeCleanup continues cleanup of a disk group although apps have not confirmed
// their deletions. Only the user can decide that. Other reasons for a pause remain.
func (s *DiskGroupService) ResumeCleanup(groupID uint) error {
	group, err := s.GetByID(groupID)
	if err != nil {
		return err
	}
	s.stuck.remove(func(d db.StuckDeletion) bool { return d.DiskGroupID == groupID })
	s.addPauses(group)
	s.publishResumed(*group)
	return nil
}

// addPauses fills in the reasons for a pause that are not stored.
func (s *DiskGroupService) addPauses(group *db.DiskGroup) {
	group.StuckDeletions = s.stuck.of(group.ID)
	group.RecycleBins = s.bins.of(group.ID)
	group.MissingData = s.missing.all()
}

// publishResumed does nothing if the group is still paused for another reason.
func (s *DiskGroupService) publishResumed(group db.DiskGroup) {
	if group.HasPauseReason() {
		return
	}
	s.bus.Publish(events.DiskGroupResumedEvent{DiskGroupID: group.ID, MountPath: group.DiskID().String()})
}
