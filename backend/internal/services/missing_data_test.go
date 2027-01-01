package services

import (
	"slices"
	"testing"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/engine"
	"capacitarr/internal/integrations"
)

func TestNeededData(t *testing.T) {
	const radarr, sonarr, plex, seerr, lidarr, disabled = 1, 2, 3, 4, 5, 6
	config := func(id uint, kind string) db.IntegrationConfig {
		return db.IntegrationConfig{ID: id, Type: kind, Name: kind}
	}
	rule := func(id uint, field, effect string, enabled bool) db.CustomRule {
		return db.CustomRule{IntegrationID: &id, Field: field, Effect: effect, Enabled: enabled}
	}
	requests := integrations.MissingData{IntegrationID: seerr, Kind: integrations.EnrichCapRequestData}
	plays := integrations.MissingData{IntegrationID: plex, Kind: integrations.EnrichCapWatchData}
	collections := integrations.MissingData{IntegrationID: plex, Kind: integrations.EnrichCapCollections}
	media := func(id uint) integrations.MissingData {
		return integrations.MissingData{IntegrationID: id, Kind: integrations.DataMedia}
	}

	for _, tt := range []struct {
		name       string
		missing    []integrations.MissingData
		rules      []db.CustomRule
		collection []uint // Integrations with collection deletion
		want       []integrations.MissingData
	}{
		{name: "nothing is missing", rules: []db.CustomRule{rule(radarr, "requested", "always_keep", true)}},
		{name: "nothing needs it", missing: []integrations.MissingData{plays, requests, collections, media(sonarr)}},
		{name: "a rule needs it", missing: []integrations.MissingData{plays, requests},
			rules: []db.CustomRule{rule(radarr, "requested", "always_keep", true)}, want: []integrations.MissingData{requests}},
		{name: "a rule needs two kinds", missing: []integrations.MissingData{requests, plays, requests},
			rules: []db.CustomRule{rule(radarr, "watchedbyreq", "always_keep", true)}, want: []integrations.MissingData{plays, requests}},
		{name: "the rule is off", missing: []integrations.MissingData{requests}, rules: []db.CustomRule{rule(radarr, "requested", "always_keep", false)}},
		{name: "the rule only changes the score", missing: []integrations.MissingData{requests}, rules: []db.CustomRule{rule(radarr, "requested", "prefer_keep", true)}},
		{name: "the app of the rule is off", missing: []integrations.MissingData{requests}, rules: []db.CustomRule{rule(disabled, "requested", "always_keep", true)}},
		{name: "collections are deleted", missing: []integrations.MissingData{collections}, collection: []uint{plex}, want: []integrations.MissingData{collections}},
		{name: "only other collections are deleted", missing: []integrations.MissingData{collections, media(sonarr)}, collection: []uint{radarr}},
		{name: "a rule needs the collections", missing: []integrations.MissingData{collections},
			rules: []db.CustomRule{rule(radarr, "incollection", "always_keep", true)}, want: []integrations.MissingData{collections}},
		{name: "items of collections are missing", missing: []integrations.MissingData{media(sonarr), media(lidarr)}, collection: []uint{plex},
			want: []integrations.MissingData{media(sonarr)}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			configs := []db.IntegrationConfig{config(radarr, "radarr"), config(sonarr, "sonarr"), config(plex, "plex"), config(seerr, "seerr"), config(lidarr, "lidarr")}
			for i := range configs {
				configs[i].CollectionDeletion = slices.Contains(tt.collection, configs[i].ID)
			}
			var got []integrations.MissingData
			for _, m := range NeededData(tt.missing, tt.rules, configs) {
				got = append(got, integrations.MissingData{IntegrationID: m.IntegrationID, Kind: m.Kind})
				if m.Name == "" || missingDataNames[m.Kind] == "" {
					t.Errorf("%+v has no name for messages", m)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// fakeServer provides every kind of data for a movie.
type fakeServer struct{}

var fakeMovie = integrations.NewTMDbKey(integrations.MediaTypeMovie, 1)

func (fakeServer) GetBulkWatchData() (map[integrations.TMDbKey]*integrations.WatchData, error) {
	now := time.Now()
	return map[integrations.TMDbKey]*integrations.WatchData{fakeMovie: {PlayCount: 1, LastPlayed: &now, Users: []string{"mal"}, AddedAt: &now}}, nil
}
func (fakeServer) GetRequestedMedia() ([]integrations.MediaRequest, error) {
	return []integrations.MediaRequest{{Key: fakeMovie, RequestedBy: "mal"}}, nil
}
func (fakeServer) GetWatchlistItems() (map[integrations.TMDbKey]bool, error) {
	return map[integrations.TMDbKey]bool{fakeMovie: true}, nil
}
func (fakeServer) GetCollectionMemberships() (map[integrations.TMDbKey][]string, error) {
	return map[integrations.TMDbKey][]string{fakeMovie: {"mal"}}, nil
}
func (fakeServer) GetLabelMemberships() (map[integrations.TMDbKey][]string, error) {
	return map[integrations.TMDbKey][]string{fakeMovie: {"mal"}}, nil
}

// Leaves out one kind of data at a time. If that changes whether a rule matches, the
// cleanup must know that the rule needs it.
func TestRequiredData_CoversEveryRuleField(t *testing.T) {
	enrichers := []integrations.Enricher{
		integrations.NewBulkWatchEnricher("", 1, fakeServer{}),
		integrations.NewRequestEnricher(fakeServer{}),
		integrations.NewWatchlistEnricher("", 1, fakeServer{}),
		integrations.NewCollectionEnricher("", 1, 1, fakeServer{}),
		integrations.NewLabelEnricher("", 1, 1, fakeServer{}),
	}
	load := func(without integrations.Enricher) integrations.MediaItem {
		added := time.Now().AddDate(-1, 0, 0)
		items := []integrations.MediaItem{{IntegrationID: 1, Type: integrations.MediaTypeMovie, TMDbID: 1, AddedAt: &added}}
		pipeline := integrations.NewEnrichmentPipeline()
		pipeline.Add(integrations.NewCrossReferenceEnricher())
		for _, e := range enrichers {
			if e != without {
				pipeline.Add(e)
			}
		}
		pipeline.Run(items)
		return items[0]
	}
	complete := load(nil)

	id := uint(1)
	fields := append((&RulesService{}).GetFieldDefinitions("", EnrichmentPresence{true, true, true, true, true, true}), hasLabelField)
	dependent := 0
	for _, field := range fields {
		for _, e := range enrichers {
			incomplete := load(e)
			changed := false
			for _, operator := range field.Operators {
				for _, value := range []string{"true", "1", "mal"} {
					rules := []db.CustomRule{{IntegrationID: &id, Field: field.Field, Operator: operator, Value: value, Effect: effectAlwaysKeep, Enabled: true}}
					with, _, _, _ := engine.ApplyRulesExported(complete, rules)
					without, _, _, _ := engine.ApplyRulesExported(incomplete, rules)
					changed = changed || with != without
				}
			}
			needs := slices.ContainsFunc(e.(integrations.EnrichmentCapabilityProvider).EnrichmentCapabilities(), func(kind string) bool {
				return slices.Contains(engine.RequiredData(db.CustomRule{Field: field.Field}), kind)
			})
			if changed != needs {
				t.Errorf("without %T, the result of %q rules changes: %v, but RequiredData says %v", e, field.Field, changed, needs)
			}
			if changed {
				dependent++
			}
		}
	}
	if dependent < 12 {
		t.Errorf("only %d fields depend on other services, so this test proves little", dependent)
	}
}

// Every run reports what is missing, but the user only needs to hear about a change.
func TestSetMissingData_PausesEveryGroupAndReportsChangesOnce(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewDiskGroupService(database, bus)
	for _, group := range []db.DiskGroup{
		{MountPath: "/movies", TotalBytes: 1000, ThresholdPct: 85, TargetPct: 75, Mode: db.ModeAuto},
		{MountPath: "/tv", TotalBytes: 1000, ThresholdPct: 85, TargetPct: 75, Mode: db.ModeSunset},
	} {
		if err := database.Create(&group).Error; err != nil {
			t.Fatal(err)
		}
	}
	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	requests := db.MissingData{IntegrationID: 1, Name: "Seerr", Kind: integrations.EnrichCapRequestData}
	labels := db.MissingData{IntegrationID: 2, Name: "Plex", Kind: integrations.EnrichCapLabels}
	const pausedMsg = "Nothing is cleaned up automatically, because data that protects media is missing: requests from Seerr"
	for _, step := range []struct {
		name    string
		missing []db.MissingData
		want    []string
	}{
		{"never missing", nil, nil},
		{"missing", []db.MissingData{requests}, []string{pausedMsg}},
		{"still missing", []db.MissingData{requests}, nil},
		{"more is missing", []db.MissingData{requests, labels}, []string{pausedMsg + ", labels from Plex"}},
		{"back", nil, []string{"Cleanup continues for /movies", "Cleanup continues for /tv"}},
		{"still there", nil, nil},
	} {
		svc.SetMissingData(step.missing)
		var got []string
		for len(ch) > 0 {
			got = append(got, (<-ch).EventMessage())
		}
		if !slices.Equal(got, step.want) {
			t.Errorf("%s: events = %q, want %q", step.name, got, step.want)
		}
		groups, err := svc.List()
		if err != nil {
			t.Fatal(err)
		}
		for _, group := range groups {
			if group.Paused() != (len(step.missing) > 0) {
				t.Errorf("%s: %s paused = %v", step.name, group.MountPath, group.Paused())
			}
			if err := svc.ResumeCleanup(group.ID); err != nil {
				t.Fatal(err)
			}
			for len(ch) > 0 {
				<-ch
			}
		}
	}
}
