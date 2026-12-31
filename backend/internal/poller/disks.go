package poller

import (
	"cmp"
	"log/slog"
	"maps"
	"slices"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
	"capacitarr/internal/services"
)

// diskAssignment says which disks hold media, and which integrations use them.
type diskAssignment struct {
	disks     map[db.DiskID]integrations.DiskSpace
	readings  map[db.DiskID]map[uint]integrations.DiskSpace // disk → what each integration on it reported
	undecided []db.DiskChoice                               // integrations on a split path whose disk is unknown
	offline   []uint                                        // integrations on a known disk that were not measured in this run
}

// assignDisks finds the disks that hold media. Items are matched to the most
// specific mount path that any integration reports, so an integration can have media
// under a path that only another one reports. It then uses that path too, with the
// numbers of its own disk. The two are compared like integrations that report the
// same path: they share a disk, unless their numbers differ or the user says so.
//
// groups are the known disk groups. They keep a path in use while the integration
// that reports it is offline. Otherwise, the others would move to a new group in the
// default mode, past a pause or the mode that the user set.
func assignDisks(fetched fetchResult, groups []services.DiskGroupWithIntegrations, choices db.DiskChoices) diskAssignment {
	result := diskAssignment{
		disks:    make(map[db.DiskID]integrations.DiskSpace),
		readings: make(map[db.DiskID]map[uint]integrations.DiskSpace),
	}

	offline := make(map[uint]bool)
	offlinePaths := make(map[string]bool)
	remember := func(mountPath string, integrationID uint) {
		if _, measured := fetched.mounts[integrationID]; !measured {
			offline[integrationID] = true
			offlinePaths[mountPath] = true
		}
	}
	for _, g := range groups {
		for _, i := range g.Integrations {
			remember(g.MountPath, i.ID)
		}
	}
	for mountPath, disks := range choices {
		for id := range disks {
			remember(mountPath, id)
		}
	}
	result.offline = slices.Collect(maps.Keys(offline))

	known := make(map[string]integrations.DiskSpace)
	for path := range offlinePaths {
		known[path] = integrations.DiskSpace{Path: path}
	}
	for _, mounts := range fetched.mounts {
		maps.Copy(known, mounts)
	}
	rootFolders := make(map[string]bool)
	for _, folders := range fetched.rootFolders {
		for _, f := range folders {
			rootFolders[f] = true
		}
	}
	mediaMounts := findMediaMounts(known, rootFolders)
	for path := range offlinePaths {
		// "/" holds everything, so it only counts if findMediaMounts kept it.
		if path != "/" {
			mediaMounts[path] = true
		}
	}

	assign := func(id uint, mountPath string, disk integrations.DiskSpace, measured bool) {
		number, ok := choices.NumberFor(mountPath, id)
		if !ok {
			slog.Warn("Skipping a disk until the user chooses which one the integration uses",
				"component", "poller", "integrationID", id, "path", mountPath)
			result.undecided = append(result.undecided, db.DiskChoice{MountPath: mountPath, IntegrationID: id})
			return
		}
		disk.Path = mountPath
		diskID := db.DiskID{MountPath: mountPath, Number: number}
		if result.readings[diskID] == nil {
			result.readings[diskID] = make(map[uint]integrations.DiskSpace)
		}
		result.readings[diskID][id] = disk
		if existing, ok := result.disks[diskID]; measured && (!ok || disk.TotalBytes > existing.TotalBytes) {
			result.disks[diskID] = disk
		}
	}

	mediaPaths := slices.Collect(maps.Keys(mediaMounts))
	for id, own := range fetched.mounts {
		for path, disk := range own {
			if mediaMounts[path] {
				assign(id, path, disk, true)
			}
		}

		ownPaths := slices.Collect(maps.Keys(own))
		for path := range usedMounts(fetched, id, mediaPaths) {
			if _, reported := own[path]; reported {
				continue
			}
			// Without a mount for the path, the size is unknown. The integration still
			// belongs to the disk, so that the user can choose another one for it.
			ownMount, measured := db.BestMount(path, ownPaths)
			slog.Debug("Integration has media under a mount path that another one reports", "component", "poller",
				"integrationID", id, "path", path, "ownMount", ownMount)
			assign(id, path, own[ownMount], measured)
		}
	}
	return result
}

// usedMounts returns the media mounts that hold media of an integration.
func usedMounts(fetched fetchResult, integrationID uint, mediaMounts []string) map[string]bool {
	used := make(map[string]bool)
	add := func(path string) {
		if mount, ok := db.BestMount(path, mediaMounts); ok {
			used[mount] = true
		}
	}
	for _, f := range fetched.rootFolders[integrationID] {
		add(f)
	}
	for i := range fetched.allItems {
		if fetched.allItems[i].IntegrationID == integrationID {
			add(fetched.allItems[i].Path)
		}
	}
	return used
}

// recycleBinsOn returns the recycle bins of the integrations that use a disk, sorted by
// integration.
func recycleBinsOn(diskID db.DiskID, pctx *pollContext, layout db.DiskLayout) []db.RecycleBin {
	users := make(map[uint]bool)
	for id := range pctx.assigned.readings[diskID] {
		users[id] = true
	}
	// An integration has no reading if its disks could not be read in this run, but its
	// items can still be deleted if the user chose its disk.
	for _, item := range pctx.fetched.allItems {
		if _, hasBin := pctx.fetched.recycleBins[item.IntegrationID]; hasBin && !users[item.IntegrationID] {
			if disk, ok := layout.DiskOf(item.IntegrationID, item.Path); ok && disk == diskID {
				users[item.IntegrationID] = true
			}
		}
	}

	var bins []db.RecycleBin
	for _, config := range pctx.configs {
		if bin, ok := pctx.fetched.recycleBins[config.ID]; ok && users[config.ID] {
			bin.Name = config.Name
			bins = append(bins, bin)
		}
	}
	slices.SortFunc(bins, func(a, b db.RecycleBin) int { return cmp.Compare(a.IntegrationID, b.IntegrationID) })
	return bins
}
