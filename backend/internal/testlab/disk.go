package testlab

import (
	"fmt"
	"strings"
	"sync"
)

// GB is a unit for describing disks and files.
const GB int64 = 1 << 30

// Disk is a physical disk. Mount the same Disk in several services to model
// storage they share, or a Disk of its own in each to model separate storage.
// Paths do not identify a disk: two services can mount different disks at the
// same path, because each runs in its own container.
type Disk struct {
	mu    sync.Mutex
	total int64
	used  int64
}

// NewDisk creates a disk. The other bytes are taken up by files that no service
// manages, so deleting media never frees them.
func NewDisk(total, other int64) *Disk {
	d := &Disk{total: total}
	d.store(other)
	return d
}

// Space returns the total and free bytes.
func (d *Disk) Space() (total, free int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.total, d.total - d.used
}

// store panics if the files do not fit, because the scenario is then wrong.
func (d *Disk) store(bytes int64) {
	if !d.tryStore(bytes) {
		panic(fmt.Sprintf("testlab: %d bytes do not fit on the disk", bytes))
	}
}

// tryStore reports whether the files fit, and stores them if they do.
func (d *Disk) tryStore(bytes int64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.used+bytes > d.total {
		return false
	}
	d.used += bytes
	return true
}

func (d *Disk) remove(bytes int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.used -= bytes
}

// Mount makes a disk available to a service at a path.
type Mount struct {
	Path string
	Disk *Disk
	// NoSize makes the service report the disk with a size of 0.
	NoSize bool
	// Unlisted makes the service leave the disk out when it reports its disks.
	Unlisted bool
}

// diskAt returns the disk that holds path: that of the most specific mount.
func diskAt(mounts []Mount, path string) *Disk {
	var best Mount
	for _, m := range mounts {
		inside := path == m.Path || strings.HasPrefix(path, strings.TrimSuffix(m.Path, "/")+"/")
		if inside && len(m.Path) > len(best.Path) {
			best = m
		}
	}
	if best.Disk == nil {
		panic("testlab: no disk is mounted at " + path)
	}
	return best.Disk
}
