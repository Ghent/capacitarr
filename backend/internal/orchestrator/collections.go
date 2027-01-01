package orchestrator

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"capacitarr/internal/db"
	"capacitarr/internal/engine"
	"capacitarr/internal/integrations"
)

// collection is a group of items that are deleted together or not at all.
type collection struct {
	name    string
	members []integrations.MediaItem
	checked bool // Whether kept is known
	kept    bool
	// selected is set once the members were handed on, so that they are not again when
	// the next of them comes up.
	selected bool
}

// collectionKey identifies a collection. The integration is 0 if the members can belong
// to several, which is the case for collections of media servers.
type collectionKey struct {
	integrationID uint
	name          string
}

// mayDeleteFrom reports whether this run may delete items from a disk group, because
// they are in a collection with an item that it selected. Another group must allow the
// same as the one that is cleaned: it has the same mode and is not paused. An
// escalation deletes without a countdown, which only the full disk itself justifies.
func (o *Orchestrator) mayDeleteFrom(ectx *evaluationContext, group db.DiskGroup) bool {
	if group.ID == ectx.group.ID {
		return true
	}
	if ectx.escalating || group.Mode != ectx.group.Mode || group.Paused() || !PolicyFor(group).OK {
		return false
	}
	if _, checked := ectx.otherGroups[group.ID]; !checked {
		ectx.otherGroups[group.ID] = o.loadSnoozedKeys(ectx, group) &&
			(group.Mode != db.ModeSunset || o.loadSunsettedKeys(ectx, group))
	}
	return ectx.otherGroups[group.ID]
}

// expandCollections returns the items to delete for a candidate: all members of its
// collections, or only itself if it is in none. It returns no items if the candidate
// must be skipped, and an error if that could not be found out.
func (o *Orchestrator) expandCollections(ectx *evaluationContext, ev engine.EvaluatedItem, skipped *skipStats) ([]processItem, error) {
	single := []processItem{{item: ev.Item, diskGroupID: ectx.group.ID, score: ev.Score, factors: ev.Factors}}

	collections, err := o.collectionsOf(ectx, ev.Item)
	if err != nil {
		return nil, err
	}
	if len(collections) == 0 {
		return single, nil
	}
	kept, err := o.mustKeep(ectx, collections)
	if err != nil {
		return nil, err
	}
	if kept {
		skipped.collection++
		slog.Debug("Skipping an item of a collection that is kept", "component", "poller", "media", ev.Item.Title)
		return nil, nil
	}
	if !slices.ContainsFunc(collections, func(c *collection) bool { return !c.selected }) {
		slog.Debug("Skipping already-expanded collection member", "component", "poller", "media", ev.Item.Title)
		return nil, nil
	}

	seen := make(map[string]bool)
	var members []integrations.MediaItem
	var names []string
	for _, c := range collections {
		if c.selected {
			continue
		}
		c.selected = true
		if len(c.members) <= 1 {
			continue
		}
		for _, member := range c.members {
			if key := db.ItemKey(member.IntegrationID, member.ExternalID); !seen[key] {
				seen[key] = true
				members = append(members, member)
			}
		}
		names = append(names, c.name)
	}
	if len(members) == 0 {
		return single, nil
	}

	groupName := strings.Join(names, ", ")
	expanded := make([]processItem, 0, len(members))
	for _, member := range members {
		group, _ := ectx.disks.groupOf(member) // mustKeep has checked that there is one
		expanded = append(expanded, processItem{
			item:            member,
			diskGroupID:     group.ID,
			score:           ev.Score,
			factors:         ev.Factors,
			collectionGroup: groupName,
		})
	}

	ectx.groupAcc.Collections++
	slog.Info("Collection expanded for deletion", "component", "poller",
		"trigger", ev.Item.Title, "collections", groupName, "memberCount", len(members))
	return expanded, nil
}

// mustKeep reports whether any of these collections, which share an item, must be kept.
//
// If a collection is kept, all of its items stay. Another collection with one of them
// must then be kept too, and so on. This therefore looks at every collection that is
// linked to these through shared items.
func (o *Orchestrator) mustKeep(ectx *evaluationContext, collections []*collection) (bool, error) {
	linked := slices.Clone(collections)
	seen := make(map[*collection]bool)
	for _, c := range linked {
		seen[c] = true
	}

	kept := false
	for i := 0; i < len(linked) && !kept; i++ {
		c := linked[i]
		if c.checked {
			kept = c.kept
			continue
		}
		if reason := o.keepReason(ectx, c); reason != "" {
			slog.Info("Collection skipped", "component", "poller", "collection", c.name, "reason", reason)
			kept = true
			break
		}
		for _, member := range c.members {
			others, err := o.collectionsOf(ectx, member)
			if err != nil {
				return false, err
			}
			for _, other := range others {
				if !seen[other] {
					seen[other] = true
					linked = append(linked, other)
				}
			}
		}
	}
	for _, c := range linked {
		c.checked, c.kept = true, kept
	}
	return kept, nil
}

// keepReason says why a member of a collection must not be deleted. It is empty if all
// of them may be.
func (o *Orchestrator) keepReason(ectx *evaluationContext, c *collection) string {
	for _, member := range c.members {
		// Without this, the mode and the pause of another disk would be ignored.
		if group, ok := ectx.disks.groupOf(member); !ok || !o.mayDeleteFrom(ectx, group) {
			return fmt.Sprintf("this run may not delete from the disk of %q", member.Title)
		}
		if isProtected, _, _, _ := engine.ApplyRulesExported(member, ectx.rules); isProtected {
			return fmt.Sprintf("%q has an always_keep rule", member.Title)
		}
		if ectx.snoozedKeys[db.ItemKey(member.IntegrationID, member.ExternalID)] {
			return fmt.Sprintf("%q is snoozed or saved", member.Title)
		}
	}
	return ""
}

// collectionsOf returns the collections of an item that are deleted as a whole. The user
// turns that on for each integration that provides collections. If a setting cannot be
// loaded, it returns an error, because deleting the item alone would bypass members that
// are protected or snoozed.
func (o *Orchestrator) collectionsOf(ectx *evaluationContext, item integrations.MediaItem) ([]*collection, error) {
	var collections []*collection
	for _, name := range item.Collections {
		isMember, err := o.isMember(ectx, item, name)
		if err != nil {
			return nil, err
		}
		if !isMember {
			continue
		}
		c, err := o.resolveCollection(ectx, item, name)
		if err != nil {
			return nil, err
		}
		collections = append(collections, c)
	}
	return collections, nil
}

// isMember reports whether an item belongs to the collection with this name. Only the
// integrations with collection deletion turned on count. Others can have a collection
// with the same name, but the user does not want its items to be deleted together.
func (o *Orchestrator) isMember(ectx *evaluationContext, item integrations.MediaItem, name string) (bool, error) {
	for _, id := range item.CollectionSources[name] {
		if on, err := o.deletesCollections(ectx, id); on || err != nil {
			return on, err
		}
	}
	return false, nil
}

// deletesCollections reports whether an integration has collection deletion turned on.
func (o *Orchestrator) deletesCollections(ectx *evaluationContext, integrationID uint) (bool, error) {
	config, err := o.getIntegrationConfig(ectx, integrationID)
	if err != nil {
		slog.Error("Failed to load collection settings, skipping candidate", "component", "poller",
			"integrationID", integrationID, "error", err)
		return false, err
	}
	return config != nil && config.CollectionDeletion, nil
}

// resolveCollection finds the members of one collection of an item. If it is a collection
// of the item's app, it asks the app first. Otherwise, or if the app does not know it, it
// looks for the name in the whole library.
func (o *Orchestrator) resolveCollection(ectx *evaluationContext, item integrations.MediaItem, name string) (*collection, error) {
	key := collectionKey{item.IntegrationID, name}
	if c, ok := ectx.collections[key]; ok {
		return c, nil
	}
	if slices.Contains(item.CollectionSources[name], item.IntegrationID) {
		on, err := o.deletesCollections(ectx, item.IntegrationID)
		if err != nil {
			return nil, err
		}
		if on {
			if members := membersFromApp(ectx, item, name); members != nil {
				ectx.collections[key] = &collection{name: name, members: members}
				return ectx.collections[key], nil
			}
		}
	}

	anyApp := collectionKey{name: name}
	if ectx.collections[anyApp] == nil {
		c := &collection{name: name}
		for _, other := range ectx.allItems {
			isMember, err := o.isMember(ectx, other, name)
			if err != nil {
				return nil, err
			}
			if isMember {
				c.members = append(c.members, other)
			}
		}
		ectx.collections[anyApp] = c
	}
	ectx.collections[key] = ectx.collections[anyApp]
	return ectx.collections[key], nil
}

// membersFromApp asks the app of an item for the members of a collection. It returns nil
// if the app does not know the collection, or not as one that the item is in.
func membersFromApp(ectx *evaluationContext, item integrations.MediaItem, name string) []integrations.MediaItem {
	resolver, ok := ectx.registry.CollectionResolver(item.IntegrationID)
	if !ok {
		return nil
	}
	lookup := item
	lookup.Collections = []string{name} // It only looks at the first one
	members, err := resolver.ResolveCollectionMembers(lookup)
	if err != nil {
		slog.Error("Collection resolution failed, looking in the library instead", "component", "poller",
			"media", item.Title, "collection", name, "error", err)
		return nil
	}
	if len(members) <= 1 || !slices.ContainsFunc(members, func(m integrations.MediaItem) bool { return m.ExternalID == item.ExternalID }) {
		return nil
	}

	// The app does not have the data from other apps, such as who watched an item. The
	// rules and the other collections of a member need it.
	if ectx.libraryItems == nil {
		ectx.libraryItems = make(map[string]integrations.MediaItem, len(ectx.allItems))
		for _, known := range ectx.allItems {
			ectx.libraryItems[db.ItemKey(known.IntegrationID, known.ExternalID)] = known
		}
	}
	members = slices.Clone(members)
	for i, member := range members {
		if known, ok := ectx.libraryItems[db.ItemKey(member.IntegrationID, member.ExternalID)]; ok {
			members[i] = known
		}
	}
	return members
}
