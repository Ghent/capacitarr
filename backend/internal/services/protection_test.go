package services

import (
	"strings"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
)

type fakeLibrary []integrations.MediaItem

func (l fakeLibrary) Library() ([]integrations.MediaItem, error) { return l, nil }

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
	checker := NewProtectionChecker(rules, library)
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

func TestPreviewService_LibraryOutlastsRuleChanges(t *testing.T) {
	s := NewPreviewService(setupTestDB(t), newTestBus(t))
	s.SetLibrary([]integrations.MediaItem{{IntegrationID: 1, ExternalID: "1", Labels: []string{"keep"}}})
	s.InvalidatePreviewCache("rule_created")

	// A media server is offline, so the label is missing.
	s.addToLibrary([]integrations.MediaItem{{IntegrationID: 1, ExternalID: "1"}, {IntegrationID: 1, ExternalID: "2"}})

	library, err := s.Library()
	if err != nil || len(library) != 2 || len(library[0].Labels) != 1 {
		t.Errorf("library = %+v, %v; want the item with its label and the new one", library, err)
	}
}
