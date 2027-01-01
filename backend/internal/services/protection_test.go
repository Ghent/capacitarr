package services

import (
	"slices"
	"strings"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/db/dbtest"
	"capacitarr/internal/integrations"
)

type fakeLibrary []integrations.MediaItem

func (l fakeLibrary) Library() (Library, error) { return Library{Items: l}, nil }

func TestFindProtection(t *testing.T) {
	keep := []string{"keep"}
	crew := []string{"Crew, The"}
	library := fakeLibrary{
		{ExternalID: "1", Type: integrations.MediaTypeMovie, Title: "Serenity", Tags: keep},
		{ExternalID: "2", Type: integrations.MediaTypeMovie, Title: "Serenity 2"},
		{ExternalID: "3", Type: integrations.MediaTypeMovie, Title: "Serenity 3", Collections: crew},
		{ExternalID: "4", Type: integrations.MediaTypeMovie, Title: "Serenity 4", Collections: crew, Tags: keep},
		{ExternalID: "5", Type: integrations.MediaTypeShow, Title: "Firefly"},
		{ExternalID: "5:1", Type: integrations.MediaTypeSeason, Title: "Firefly - Season 1", ShowExternalID: "5", Tags: keep},
		{ExternalID: "5:2", Type: integrations.MediaTypeSeason, Title: "Firefly - Season 2", ShowExternalID: "5"},
		{ExternalID: "6", Type: integrations.MediaTypeShow, Title: "Firefly"},
	}
	tests := []struct {
		name, id, group, want string // want is part of the reason, or empty if not protected
		wantErr               bool
	}{
		{name: "matching rule", id: "1", want: "tag == keep"},
		{name: "no matching rule", id: "2"},
		{name: "member of a collection that is deleted as a whole", id: "3", group: "Other, Crew, The", want: "Serenity 4"},
		{name: "member of a collection that is not", id: "3"},
		{name: "collection with a similar name", id: "3", group: "Crew, The Second"},
		{name: "show with a protected season", id: "5", want: "Season 1"},
		{name: "season next to a protected one", id: "5:2"},
		{name: "other show with the same title", id: "6"},
		{name: "unknown item", id: "99", wantErr: true},
	}

	database := setupTestDB(t)
	integrationID := seedIntegration(t, database)
	for i := range library {
		library[i].IntegrationID = integrationID
	}
	rules := NewRulesService(database, newTestBus(t))
	checker := NewProtectionChecker(rules, library, NewIntegrationService(database, newTestBus(t)))
	if got, err := checker.FindProtection(integrationID, "99", ""); got != nil || err != nil {
		t.Errorf("without rules, nothing has to be looked up: got %v, %v", got, err)
	}
	for _, effect := range []string{"always_keep", "prefer_remove"} {
		if _, err := rules.Create(db.CustomRule{
			IntegrationID: &integrationID, Field: "tag", Operator: "==", Value: "keep", Effect: effect, Enabled: true,
		}); err != nil {
			t.Fatal(err)
		}
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := checker.FindProtection(integrationID, tt.id, tt.group)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, want one: %v", err, tt.wantErr)
			}
			if (got != nil) != (tt.want != "") {
				t.Fatalf("protection = %+v, want %q", got, tt.want)
			}
			if got != nil && !strings.Contains(got.Reason, tt.want) {
				t.Errorf("reason = %q, want it to contain %q", got.Reason, tt.want)
			}
		})
	}
}

// Servers can have collections with the same name. Only those with collection deletion
// turned on count, as in a run (#209).
func TestFindProtection_CollectionsOfSeveralServers(t *testing.T) {
	database := setupTestDB(t)
	radarr, on, off := seedIntegration(t, database), seedIntegration(t, database), seedIntegration(t, database)
	if err := database.Model(&db.IntegrationConfig{}).Where("id = ?", on).Update("collection_deletion", true).Error; err != nil {
		t.Fatal(err)
	}
	rules := NewRulesService(database, newTestBus(t))
	if _, err := rules.Create(db.CustomRule{
		IntegrationID: &radarr, Field: "title", Operator: "==", Value: "Serenity 2", Effect: effectAlwaysKeep, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	movie := func(id, title string, servers ...uint) integrations.MediaItem {
		return integrations.MediaItem{
			IntegrationID: radarr, ExternalID: id, Type: integrations.MediaTypeMovie, Title: title,
			Collections: []string{"Favorites"}, CollectionSources: map[string][]uint{"Favorites": servers},
		}
	}
	for _, tt := range []struct {
		name            string
		item, protected []uint // Servers that have the movies in the collection
		want            bool
	}{
		{"both on the server that is on", []uint{on}, []uint{on}, true},
		{"the protected one only on the server that is off", []uint{on}, []uint{off}, false},
		{"the protected one on both", []uint{on}, []uint{off, on}, true},
		{"turned off since the item was queued", []uint{off}, []uint{off}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			library := fakeLibrary{movie("1", "Serenity", tt.item...), movie("2", "Serenity 2", tt.protected...)}
			checker := NewProtectionChecker(rules, library, NewIntegrationService(database, newTestBus(t)))
			if got, err := checker.FindProtection(radarr, "1", "Favorites"); (got != nil) != tt.want || err != nil {
				t.Errorf("protection = %+v (error %v), want one: %v", got, err, tt.want)
			}
		})
	}

	t.Run("the settings cannot be loaded", func(t *testing.T) {
		checker := NewProtectionChecker(rules, fakeLibrary{movie("1", "Serenity", on)}, NewIntegrationService(database, newTestBus(t)))
		dbtest.Fail(t, database, dbtest.Read, "integration_configs", 0)
		if _, err := checker.FindProtection(radarr, "1", "Favorites"); err == nil {
			t.Error("no error, so the item would be deleted")
		}
	})
}

type incompleteLibrary Library

func (l incompleteLibrary) Library() (Library, error) { return Library(l), nil }

// If a rule may protect the item with data that is missing, it must not be deleted.
func TestFindProtection_MissingData(t *testing.T) {
	database := setupTestDB(t)
	radarr, sonarr := seedIntegration(t, database), seedIntegration(t, database)
	rules := NewRulesService(database, newTestBus(t))
	if _, err := rules.Create(db.CustomRule{
		IntegrationID: &radarr, Field: "requested", Operator: "==", Value: "true", Effect: effectAlwaysKeep, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name        string
		missing     string
		incomplete  bool
		integration uint
		group       string
		wantErr     bool
	}{
		{name: "the rule needs it", missing: integrations.EnrichCapRequestData, incomplete: true, integration: radarr, wantErr: true},
		{name: "the rule is newer than the data", missing: integrations.EnrichCapRequestData, integration: radarr, wantErr: true},
		{name: "the rule is for another app", missing: integrations.EnrichCapRequestData, incomplete: true, integration: sonarr},
		{name: "no rule needs it", missing: integrations.EnrichCapLabels, integration: radarr},
		{name: "another item of the collection may be protected", missing: integrations.EnrichCapRequestData, integration: sonarr, group: "Crew", wantErr: true},
		{name: "the items of the collection are unknown", missing: integrations.EnrichCapCollections, incomplete: true, integration: sonarr, group: "Crew", wantErr: true},
		{name: "the collections of another server are unknown", missing: integrations.EnrichCapCollections, integration: sonarr, group: "Crew"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			checker := NewProtectionChecker(rules, incompleteLibrary{
				Items:      []integrations.MediaItem{{IntegrationID: tt.integration, ExternalID: "1", Collections: []string{"Crew"}}},
				Missing:    []integrations.MissingData{{IntegrationID: 9, Kind: tt.missing}},
				Incomplete: tt.incomplete,
			}, NewIntegrationService(database, newTestBus(t)))
			protection, err := checker.FindProtection(tt.integration, "1", tt.group)
			if protection != nil || (err != nil) != tt.wantErr {
				t.Errorf("got %+v, %v; want an error: %v", protection, err, tt.wantErr)
			}
		})
	}
}

func TestPreviewService_SetLibraryKeepsCompleteData(t *testing.T) {
	seerr := []integrations.MissingData{{IntegrationID: 9, Kind: integrations.EnrichCapRequestData}}
	requested := Library{Items: []integrations.MediaItem{{IntegrationID: 1, ExternalID: "1", IsRequested: true}, {IntegrationID: 2, ExternalID: "2"}}}
	unknown := Library{Items: []integrations.MediaItem{{IntegrationID: 1, ExternalID: "1"}}, Missing: seerr, Incomplete: true}
	newer := Library{Items: []integrations.MediaItem{{IntegrationID: 1, ExternalID: "3"}}}

	for _, tt := range []struct {
		name string
		sets []Library
		want []string // IDs of the items
	}{
		{"complete data is replaced by newer data", []Library{requested, newer}, []string{"3"}},
		{"complete data outlasts incomplete data", []Library{requested, unknown}, []string{"1", "2"}},
		{"incomplete data is better than none", []Library{unknown}, []string{"1"}},
		{"incomplete data is replaced", []Library{unknown, newer}, []string{"3"}},
		{"data that nothing needs may be missing", []Library{requested, {Items: newer.Items, Missing: seerr}}, []string{"3"}},
		{"the media of an app that is down stays", []Library{requested, {
			Items: newer.Items, Missing: []integrations.MissingData{{IntegrationID: 2, Kind: integrations.DataMedia}},
		}}, []string{"3", "2"}},
		{"an item that its app left out stays", []Library{requested, {
			Items: requested.Items[:1], Missing: []integrations.MissingData{{IntegrationID: 1, Kind: integrations.DataMedia}, {IntegrationID: 2, Kind: integrations.DataMedia}},
		}}, []string{"1", "2"}},
		{"the media of an app that is down goes if it lacks data", []Library{{Items: requested.Items, Missing: seerr}, {
			Items: newer.Items, Missing: []integrations.MissingData{{IntegrationID: 2, Kind: integrations.DataMedia}},
		}}, []string{"3"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := NewPreviewService(setupTestDB(t), newTestBus(t))
			for _, library := range tt.sets {
				s.SetLibrary(library)
				s.InvalidatePreviewCache("rule_created") // Only affects the preview
			}
			library, err := s.Library()
			got := make([]string, 0, len(library.Items))
			for _, item := range library.Items {
				got = append(got, item.ExternalID)
			}
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("items = %v (error %v), want %v", got, err, tt.want)
			}
		})
	}
}
