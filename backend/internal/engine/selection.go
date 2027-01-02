package engine

import "capacitarr/internal/integrations"

// Target is the disk to clean up.
type Target struct {
	Bytes int64 // The space to free on it
	// PlaceOf says where an item is, seen from this disk.
	PlaceOf func(integrations.MediaItem) Place
	// Waiting has what will be deleted anyway, by db.ItemKey: items on the countdown, and
	// items that were selected for another disk. Their space counts, and they are not
	// selected again.
	Waiting map[string]bool
}

// Place says what deleting an item means for the disk to clean up.
type Place int

const (
	// PlaceBlocked is a disk that the run may not delete from.
	PlaceBlocked Place = iota
	// PlaceHere is the disk to clean up.
	PlaceHere
	// PlaceElsewhere is another disk that the run may delete from, so that it does not
	// split a collection.
	PlaceElsewhere
)

// Selection is what to delete from a disk.
type Selection struct {
	Candidates []Candidate // In the order of the ranking, each with only the groups to delete
	Missing    int64       // The space that could not be found, or 0
}

// Select takes groups from the best candidates until enough space is found.
func Select(ranked []Candidate, target Target) Selection {
	missing := target.Bytes
	for _, c := range ranked {
		for _, group := range c.Groups {
			if target.waits(group) && target.Keep(group).Reason == "" {
				missing -= target.bytes(group)
			}
		}
	}

	var selected []Candidate
	for _, c := range ranked {
		groups := c.Groups
		c.Groups = nil
		for _, group := range groups {
			bytes := target.bytes(group)
			if missing <= 0 || bytes == 0 || target.waits(group) || target.Keep(group).Reason != "" {
				continue
			}
			c.Groups = append(c.Groups, group)
			missing -= bytes
		}
		if len(c.Groups) > 0 {
			selected = append(selected, c)
		}
	}
	return Selection{Candidates: selected, Missing: max(missing, 0)}
}

// Keep says why a group must stay in this cleanup.
func (t Target) Keep(group Group) Keep {
	if group.Keep.Reason != "" {
		return group.Keep
	}
	for _, item := range group.Items {
		if t.PlaceOf(item) == PlaceBlocked {
			return Keep{KeepDisk, item.Title}
		}
	}
	return Keep{}
}

// bytes returns the space that deleting a group frees on the disk to clean up.
func (t Target) bytes(group Group) int64 {
	var bytes int64
	for _, item := range group.Items {
		if t.PlaceOf(item) == PlaceHere {
			bytes += item.SizeBytes
		}
	}
	return bytes
}

func (t Target) waits(group Group) bool {
	for _, item := range group.Items {
		if !t.Waiting[itemKey(item)] {
			return false
		}
	}
	return true
}
