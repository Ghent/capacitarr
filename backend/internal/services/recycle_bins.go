package services

import (
	"log/slog"
	"slices"
	"sync"

	"capacitarr/internal/db"
	"capacitarr/internal/events"
)

// recycleBins holds the recycle bins that pause disk groups, as the last run saw them.
type recycleBins struct {
	mu      sync.Mutex
	byGroup map[uint][]db.RecycleBin
}

func (r *recycleBins) of(groupID uint) []db.RecycleBin {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.byGroup[groupID])
}

// replace returns the previous bins of the group.
func (r *recycleBins) replace(groupID uint, bins []db.RecycleBin) []db.RecycleBin {
	r.mu.Lock()
	defer r.mu.Unlock()
	old := r.byGroup[groupID]
	if r.byGroup == nil {
		r.byGroup = make(map[uint][]db.RecycleBin)
	}
	r.byGroup[groupID] = slices.Clone(bins)
	return old
}

// SetRecycleBins pauses cleanup of a disk group while an integration on it has its
// recycle bin on, or does not say. Every run calls it with what it found, sorted by
// integration. That is the only way to end the pause.
func (s *DiskGroupService) SetRecycleBins(group *db.DiskGroup, bins []db.RecycleBin) {
	old := s.bins.replace(group.ID, bins)
	s.addPauses(group)
	if slices.Equal(old, bins) {
		return
	}
	if len(bins) == 0 {
		s.publishResumed(*group)
		return
	}

	event := recycleBinOnEvent(*group, bins)
	slog.Warn("Paused cleanup, because of a recycle bin", "component", "diskgroup_service",
		"id", group.ID, "mount", event.MountPath, "on", event.On, "unknown", event.Unknown)
	s.bus.Publish(event)
}

func recycleBinOnEvent(group db.DiskGroup, bins []db.RecycleBin) events.RecycleBinOnEvent {
	event := events.RecycleBinOnEvent{DiskGroupID: group.ID, MountPath: group.DiskID().String(), On: []string{}, Unknown: []string{}}
	for _, bin := range bins {
		if bin.Unknown {
			event.Unknown = append(event.Unknown, bin.Name)
		} else {
			event.On = append(event.On, bin.Name)
		}
	}
	return event
}
