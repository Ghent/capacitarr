package orchestrator

import (
	"slices"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
)

// Disks holds every disk group of a run, and what is needed to tell which of them an
// item is on.
type Disks struct {
	Layout db.DiskLayout
	Groups []db.DiskGroup
	// Unloaded has the integrations of which some or all media could not be loaded. If
	// an item of theirs is not found, it may still be on its disk.
	Unloaded map[uint]bool
}

// groupOf returns the disk group that an item is on, or false if there is none.
func (d Disks) groupOf(item integrations.MediaItem) (db.DiskGroup, bool) {
	disk, ok := d.Layout.DiskOf(item.IntegrationID, item.Path)
	if !ok {
		return db.DiskGroup{}, false
	}
	i := slices.IndexFunc(d.Groups, func(g db.DiskGroup) bool { return g.DiskID() == disk })
	if i < 0 {
		return db.DiskGroup{}, false
	}
	return d.Groups[i], true
}
