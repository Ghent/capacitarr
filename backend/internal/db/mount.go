package db

import (
	"fmt"
	"slices"
	"strings"
)

// DiskID identifies a disk group. Different disks can have the same mount path in
// different containers, and the number tells those apart.
type DiskID struct {
	MountPath string
	Number    int
}

// String names the disk for people. Only a second or later disk at a path shows its
// number, so nothing changes for users who have one.
func (id DiskID) String() string {
	if id.Number > 1 {
		return fmt.Sprintf("%s (disk %d)", id.MountPath, id.Number)
	}
	return id.MountPath
}

// DiskID returns the group's identity.
func (g DiskGroup) DiskID() DiskID { return DiskID{MountPath: g.MountPath, Number: g.DiskNumber} }

// DiskChoices maps a mount path to the disk number that the user chose for each
// integration. Integrations without a choice are missing.
type DiskChoices map[string]map[uint]int

// NumberFor returns the number of the disk that an integration uses at a mount
// path. Integrations share disk 1 until the user says otherwise. Once a path has
// other disks, it returns false for an integration without a choice, because
// guessing could delete from the wrong disk.
func (c DiskChoices) NumberFor(mountPath string, integrationID uint) (int, bool) {
	if number, ok := c[mountPath][integrationID]; ok {
		return number, true
	}
	for _, number := range c[mountPath] {
		if number != 1 {
			return 0, false
		}
	}
	return 1, true
}

// DiskLayout is what is needed to tell which disk an item is on.
type DiskLayout struct {
	Disks   []DiskID // The disks that are in use
	Choices DiskChoices
	// Unmeasured holds the integrations whose disks could not be read in this run.
	// Nothing shows whether they really share a disk, unless the user said so.
	Unmeasured map[uint]bool
}

// DiskOf returns the disk that holds an item of an integration: BestMount finds
// the mount, and the integration decides between disks at the same path. It
// returns false if there is no such disk. The mount path is then only set if other
// disks have it.
//
// The engine and every other place that assigns an item to a disk group must use
// this function, so that they agree on the group and its mode.
func (l DiskLayout) DiskOf(integrationID uint, itemPath string) (DiskID, bool) {
	mounts := make([]string, len(l.Disks))
	for i, d := range l.Disks {
		mounts[i] = d.MountPath
	}
	mount, ok := BestMount(itemPath, mounts)
	if !ok {
		return DiskID{}, false
	}
	if _, chosen := l.Choices[mount][integrationID]; !chosen && l.Unmeasured[integrationID] {
		return DiskID{MountPath: mount}, false
	}
	number, ok := l.Choices.NumberFor(mount, integrationID)
	disk := DiskID{MountPath: mount, Number: number}
	return disk, ok && slices.Contains(l.Disks, disk)
}

// BestMount returns the mount that holds itemPath: the most specific one, matched
// by whole directory names, so /media/tv2 is not on /media/tv and an item on a
// nested mount belongs to that mount only. It returns false if none matches.
// To find an item's disk group, use DiskLayout.DiskOf instead.
func BestMount(itemPath string, mounts []string) (string, bool) {
	if itemPath == "" {
		return "", false
	}
	target := cleanMountPath(itemPath) + "/"
	best, bestLen := "", -1
	for _, mount := range mounts {
		clean := cleanMountPath(mount)
		if len(clean) > bestLen && strings.HasPrefix(target, clean+"/") {
			best, bestLen = mount, len(clean)
		}
	}
	return best, bestLen >= 0
}

// cleanMountPath uses forward slashes, because *arr services on Windows report
// backslash paths, and drops trailing ones. The root mount "/" becomes "".
func cleanMountPath(p string) string {
	return strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/")
}
