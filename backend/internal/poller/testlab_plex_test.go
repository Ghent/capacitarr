package poller

import (
	"slices"
	"testing"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
	"capacitarr/internal/services"
	"capacitarr/internal/testlab"
)

// labPlex returns the Plex of a lab.
func labPlex(t *testing.T, lab *testlab.Lab) *testlab.Plex {
	t.Helper()
	for _, entry := range lab.Entries() {
		if plex, ok := entry.Service.(*testlab.Plex); ok {
			return plex
		}
	}
	t.Fatal("the lab has no Plex")
	return nil
}

// Rules must protect media by what Plex knows about it. Without a rule, every movie is
// deleted, because other files alone fill the disk beyond the target.
func TestLab_PlexDataProtectsMovies(t *testing.T) {
	for name, tt := range map[string]struct {
		field, operator, value string
		want                   []string // The IDs of the movies that are left
	}{
		"no rule":    {},
		"collection": {"collection", "==", "Movie Night", []string{"1", "3"}},
		"label":      {"label", "==", "Keep", []string{"3"}},
		"plays":      {"playcount", ">", "0", []string{"4"}},
	} {
		t.Run(name, func(t *testing.T) {
			p, reg, _ := setupLab(t, "plex", db.ModeDryRun)
			group := onlyDiskGroup(t, p, reg)
			waitForEmptyQueue(t, reg)
			if tt.field != "" {
				addMovieRule(t, reg, tt.field, tt.operator, tt.value, "always_keep")
			}
			if _, err := reg.DiskGroup.UpdateThresholds(group.ID, 50, 40, nil, db.ModeAuto, nil); err != nil {
				t.Fatal(err)
			}
			p.poll()
			waitForEmptyQueue(t, reg)

			clients, err := reg.Integration.BuildIntegrationRegistry()
			if err != nil {
				t.Fatal(err)
			}
			items, err := clients.MediaSources()[integrationNamed(t, reg, "radarr").ID].GetMediaItems()
			if err != nil {
				t.Fatal(err)
			}
			left := make([]string, 0, len(items))
			for _, item := range items {
				left = append(left, item.ExternalID)
			}
			if !slices.Equal(left, tt.want) {
				t.Errorf("movies %q are left, want %q", left, tt.want)
			}
		})
	}
}

// setUpPlexSunset is a lab with Plex in sunset mode. Its disk is 90% full, and not critically.
func setUpPlexSunset(t *testing.T) (*Poller, *services.Registry, *testlab.Plex) {
	t.Helper()
	p, reg, lab := setupLab(t, "plex", db.ModeDryRun)
	group := onlyDiskGroup(t, p, reg)
	waitForEmptyQueue(t, reg)
	sunsetPct := 80.0
	if _, err := reg.DiskGroup.UpdateThresholds(group.ID, 95, 85, nil, db.ModeSunset, &sunsetPct); err != nil {
		t.Fatal(err)
	}
	return p, reg, labPlex(t, lab)
}

// plexSunsetDeps is what the daily job and the API pass to the sunset service.
func plexSunsetDeps(t *testing.T, reg *services.Registry) services.SunsetDeps {
	t.Helper()
	clients, err := reg.Integration.BuildIntegrationRegistry()
	if err != nil {
		t.Fatal(err)
	}
	return services.SunsetDeps{Registry: clients, Settings: reg.Settings, Mapping: reg.Mapping}
}

// A label in Plex can save a waiting movie. Capacitarr must not take it away when it
// changes its own labels, or the movie loses its protection (#269).
func TestLab_LabelsOfUsersStay(t *testing.T) {
	p, reg, plex := setUpPlexSunset(t)
	addMovieRule(t, reg, "label", "==", "Keep", "always_keep")
	labels := func() []string { return plex.State("Serenity", 2005).Labels }
	waits := func() bool { return slices.Contains(waitingTitles(t, reg), "Serenity") }

	plex.Label("Serenity", 2005, "Favorite")
	p.poll()
	if !waits() || !slices.Contains(labels(), "Favorite") {
		t.Errorf("waiting %v with the labels %q, want it to wait and keep the label of the user", waits(), labels())
	}

	plex.Label("Serenity", 2005, "Keep")
	p.poll()
	if waits() || !slices.Contains(labels(), "Keep") {
		t.Errorf("waiting %v with the labels %q, want it saved by its label", waits(), labels())
	}

	// A week later, the mark for saved items goes away.
	if err := reg.DB.Model(&db.SunsetQueueItem{}).Where("status = ?", db.SunsetStatusSaved).
		Update("saved_at", time.Now().AddDate(0, 0, -30)).Error; err != nil {
		t.Fatal(err)
	}
	if cleaned, err := reg.Sunset.CleanupSaved(plexSunsetDeps(t, reg)); err != nil || cleaned != 1 {
		t.Fatalf("cleaned up %d saved items (error %v), want 1", cleaned, err)
	}
	p.poll()
	if want := []string{"Favorite", "Keep"}; waits() || !slices.Equal(labels(), want) {
		t.Errorf("waiting %v with the labels %q, want only %q and no countdown", waits(), labels(), want)
	}
}

// Items have the sunset label in Plex exactly as long as they wait.
func TestLab_SunsetLabelsWaitingItemsInPlex(t *testing.T) {
	p, reg, plex := setUpPlexSunset(t)
	prefs, err := reg.Settings.GetPreferences()
	if err != nil {
		t.Fatal(err)
	}
	labelled := func() map[string]bool {
		found := map[string]bool{}
		for _, item := range []struct {
			title string
			year  int
		}{{"Serenity", 2005}, {"Serenity 2", 2009}, {"Serenity", 2019}, {"Serenity Rising", 2023}, {"Firefly", 2002}, {"Firefly", 2024}} {
			state := plex.State(item.title, item.year)
			if slices.Contains(state.Labels, prefs.SunsetLabel) {
				found[state.RatingKey] = true
			}
		}
		return found
	}

	p.poll()
	var waiting []db.SunsetQueueItem
	if err := reg.DB.Where("status = ?", db.SunsetStatusPending).Find(&waiting).Error; err != nil || len(waiting) < 2 {
		t.Fatalf("%d items are waiting (error %v), want several", len(waiting), err)
	}
	if got := labelled(); len(got) != len(waiting) {
		t.Errorf("%d items have the label, want the %d that are waiting", len(got), len(waiting))
	}

	first := waiting[0]
	key, err := reg.Mapping.Resolve(
		integrations.TMDbKeyOf(integrations.MediaType(first.MediaType), *first.TmdbID), integrationNamed(t, reg, "plex").ID)
	if err != nil || !labelled()[key] {
		t.Fatalf("%s has no label in Plex (key %q, error %v)", first.MediaName, key, err)
	}
	if err := reg.Sunset.Cancel(first.ID, plexSunsetDeps(t, reg)); err != nil {
		t.Fatal(err)
	}
	if got := labelled(); got[key] || len(got) != len(waiting)-1 {
		t.Errorf("after cancelling one, %d items have the label, want the other %d", len(got), len(waiting)-1)
	}
}
