package services

import (
	"cmp"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"capacitarr/internal/db"
	"capacitarr/internal/engine"
	"capacitarr/internal/events"
	"capacitarr/internal/integrations"
)

const effectAlwaysKeep = "always_keep"

// NeededData returns the missing data that decides whether media is protected: an
// "always keep" rule uses it, or it says what belongs to a collection that is deleted as
// a whole. Nothing may be deleted until it is back. configs are the enabled integrations.
//
// One failed integration is enough, even if others provide the same kind of data,
// because each of them knows different plays and requests.
func NeededData(missing []integrations.MissingData, rules []db.CustomRule, configs []db.IntegrationConfig) []db.MissingData {
	byID := make(map[uint]db.IntegrationConfig, len(configs))
	anyCollections := false // Whether collections that can span several apps are deleted
	for _, c := range configs {
		byID[c.ID] = c
		anyCollections = anyCollections || (c.CollectionDeletion && isMediaServer(c))
	}
	rules = slices.DeleteFunc(slices.Clone(rules), func(r db.CustomRule) bool {
		return r.IntegrationID == nil || byID[*r.IntegrationID].ID == 0
	})

	var needed []db.MissingData
	for _, m := range missing {
		config := byID[m.IntegrationID]
		var isNeeded bool
		switch m.Kind {
		case integrations.DataMedia:
			// A media server matches items by TMDb ID, which only these apps have.
			isNeeded = anyCollections && (config.Type == string(integrations.IntegrationTypeRadarr) || config.Type == string(integrations.IntegrationTypeSonarr))
		case integrations.EnrichCapCollections:
			isNeeded = config.CollectionDeletion || protectionUses(rules, m.Kind)
		default:
			isNeeded = protectionUses(rules, m.Kind)
		}
		if isNeeded {
			needed = append(needed, db.MissingData{IntegrationID: m.IntegrationID, Name: config.Name, Kind: m.Kind})
		}
	}
	slices.SortFunc(needed, func(a, b db.MissingData) int {
		return cmp.Or(cmp.Compare(a.IntegrationID, b.IntegrationID), cmp.Compare(a.Kind, b.Kind))
	})
	return slices.Compact(needed)
}

// protectionUses reports whether an enabled "always keep" rule uses a kind of data.
func protectionUses(rules []db.CustomRule, kind string) bool {
	return slices.ContainsFunc(rules, func(r db.CustomRule) bool {
		return r.Enabled && r.Effect == effectAlwaysKeep && slices.Contains(engine.RequiredData(r), kind)
	})
}

func isMediaServer(c db.IntegrationConfig) bool {
	switch integrations.IntegrationType(c.Type) { //nolint:exhaustive // Only media servers matter here
	case integrations.IntegrationTypePlex, integrations.IntegrationTypeJellyfin, integrations.IntegrationTypeEmby:
		return true
	}
	return false
}

// missingDataNames describe the kinds of missing data in messages.
var missingDataNames = map[string]string{
	integrations.EnrichCapWatchData:   "watch history",
	integrations.EnrichCapRequestData: "requests",
	integrations.EnrichCapWatchlist:   "watchlist",
	integrations.EnrichCapCollections: "collections",
	integrations.EnrichCapLabels:      "labels",
	integrations.EnrichCapAddedDates:  "dates added",
	integrations.DataMedia:            "library",
}

// missingData holds the data that every disk group waits for, as the last run saw it.
type missingData struct {
	mu   sync.Mutex
	list []db.MissingData
}

func (m *missingData) all() []db.MissingData {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.list)
}

// replace returns the previous list.
func (m *missingData) replace(list []db.MissingData) []db.MissingData {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.list
	m.list = slices.Clone(list)
	return old
}

// SetMissingData pauses cleanup of every disk group while data is missing that decides
// whether media is protected. Every run calls it with the result of NeededData. That is
// the only way to end the pause.
func (s *DiskGroupService) SetMissingData(missing []db.MissingData) {
	old := s.missing.replace(missing)
	if slices.Equal(old, missing) {
		return
	}
	if len(missing) == 0 {
		groups, err := s.List()
		if err != nil {
			slog.Error("Failed to report that cleanup continues", "component", "diskgroup_service", "error", err)
		}
		for _, group := range groups {
			s.publishResumed(group)
		}
		return
	}

	event := dataMissingEvent(missing)
	slog.Warn("Paused cleanup, because data that protects media is missing", "component", "diskgroup_service",
		"missing", strings.Join(event.Missing, ", "))
	s.bus.Publish(event)
}

func dataMissingEvent(missing []db.MissingData) events.DataMissingEvent {
	event := events.DataMissingEvent{}
	for _, m := range missing {
		event.Missing = append(event.Missing, missingDataNames[m.Kind]+" from "+m.Name)
	}
	return event
}
