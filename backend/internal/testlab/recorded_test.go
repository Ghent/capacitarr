package testlab_test

import (
	"testing"

	"capacitarr/internal/testlab"
	"capacitarr/internal/testlab/apishape"
	"capacitarr/internal/testlab/labtest"
)

// TestFakesMatchRealApps checks that the fakes send nothing that the real app does
// not. A field that only a fake sends would hide that our client reads the wrong one.
func TestFakesMatchRealApps(t *testing.T) {
	// By the path of the request and of the field. Each needs a reason.
	known := map[string]map[string]map[string]string{
		"radarr": {
			"/api/v3/movie":      {"[].collection.name": "#216: our client still reads it"},
			"/api/v3/movie/{id}": {"collection.name": "#216: our client still reads it"},
		},
	}

	scenario, err := testlab.FindScenario("plex")
	if err != nil {
		t.Fatal(err)
	}
	lab := scenario.Build()
	url := labtest.Start(t, lab)

	compared := map[string]bool{}
	for _, entry := range lab.Entries() {
		if compared[entry.Type()] {
			continue
		}
		compared[entry.Type()] = true
		t.Run(entry.Type(), func(t *testing.T) {
			app, err := apishape.Load(entry.Type())
			if err != nil {
				t.Fatalf("Record the real app with `make lab:record`: %v", err)
			}
			fake, err := apishape.Record(t.Context(), entry.Type(), url+entry.Path(), testlab.APIKey)
			if err != nil {
				t.Fatalf("The fake does not answer like the app: %v", err)
			}
			for path, answer := range fake.Answers {
				want, err := app.Answer(path)
				if err != nil {
					t.Fatal(err)
				}
				for _, difference := range apishape.Unexpected(want.FakeDifferences(answer), known[entry.Type()][path]) {
					t.Errorf("GET %s: %s", path, difference)
				}
			}
		})
	}
	if !compared["radarr"] || !compared["sonarr"] || !compared["plex"] {
		t.Errorf("compared %v, want Radarr, Sonarr, and Plex", compared)
	}
}
