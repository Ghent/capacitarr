package services

import (
	"fmt"
	"slices"
	"strings"

	"capacitarr/internal/db"
	"capacitarr/internal/engine"
	"capacitarr/internal/integrations"
)

// LibrarySource provides the library that queued deletions are checked against.
type LibrarySource interface {
	Library() ([]integrations.MediaItem, error)
}

// protectionChecker implements ProtectionChecker for the deletion worker.
type protectionChecker struct {
	rules   *RulesService
	library LibrarySource
}

// NewProtectionChecker creates a ProtectionChecker.
func NewProtectionChecker(rules *RulesService, library LibrarySource) ProtectionChecker {
	return &protectionChecker{rules: rules, library: library}
}

// FindProtection checks an item against the current rules. It uses the library data of
// the last run, because most queued items only have a title and an ID.
//
// It must not protect more than the engine does when it selects items. Otherwise, each
// run would queue the item again and never reach its target.
func (c *protectionChecker) FindProtection(integrationID uint, externalID, collectionGroup string) (*Protection, error) {
	rules, err := c.rules.GetEnabledRules()
	if err != nil {
		return nil, err
	}
	rules = slices.DeleteFunc(rules, func(r db.CustomRule) bool { return r.Effect != "always_keep" })
	if len(rules) == 0 {
		return nil, nil
	}
	library, err := c.library.Library()
	if err != nil {
		return nil, fmt.Errorf("load library: %w", err)
	}
	i := slices.IndexFunc(library, func(m integrations.MediaItem) bool {
		return m.IntegrationID == integrationID && m.ExternalID == externalID
	})
	if i < 0 {
		return nil, fmt.Errorf("item %s of integration %d is not in the library data of the last run", externalID, integrationID)
	}
	item := library[i]
	if p := protectionOf(item, rules); p != nil {
		return p, nil
	}
	for _, other := range library {
		if !deletedTogether(item, other, collectionGroup) {
			continue
		}
		if p := protectionOf(other, rules); p != nil {
			p.Reason = fmt.Sprintf("%s (%s)", p.Reason, other.Title)
			return p, nil
		}
	}
	return nil, nil
}

func protectionOf(item integrations.MediaItem, rules []db.CustomRule) *Protection {
	protected, _, reason, factors := engine.ApplyRulesExported(item, rules)
	if !protected {
		return nil
	}
	return &Protection{Reason: reason, Factors: factors}
}

// deletedTogether reports whether a rule that protects other also protects item: other is
// a season of the show, or both belong to a collection that is deleted as a whole.
func deletedTogether(item, other integrations.MediaItem, collectionGroup string) bool {
	if item.Type == integrations.MediaTypeShow && other.Type == integrations.MediaTypeSeason &&
		other.IntegrationID == item.IntegrationID && other.ShowExternalID == item.ExternalID {
		return true
	}
	if collectionGroup == "" {
		return false
	}
	// The group is a list of names, which can contain commas themselves.
	return slices.ContainsFunc(item.Collections, func(name string) bool {
		return strings.Contains(", "+collectionGroup+", ", ", "+name+", ") && slices.Contains(other.Collections, name)
	})
}
