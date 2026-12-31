package poller

import (
	"math"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
	"capacitarr/internal/services"
	"capacitarr/internal/testlab"
)

// These tests cover shows whose episode files cannot be read. Without them, a season
// looks as old as its show (#201).

// setUpNewSeason connects a Sonarr with two shows that are three years old. A season of
// the first one was imported yesterday, and a rule keeps new media. The disk is so full
// that both shows would have to go.
func setUpNewSeason(t *testing.T) (*Poller, *services.Registry, *testlab.Lab) {
	t.Helper()
	old := time.Now().AddDate(-3, 0, 0)
	lab := testlab.New(testlab.Entry{Name: "sonarr", Service: testlab.NewSonarr(
		testlab.Storage{
			Mounts:      []testlab.Mount{{Path: "/tv", Disk: testlab.NewDisk(100*testlab.GB, 40*testlab.GB)}},
			RootFolders: []string{"/tv"},
		},
		testlab.Show{Title: "Firefly", Year: 2002, Added: old, Seasons: []testlab.Season{
			{Number: 1, Episodes: 4, EpisodeSize: 10 * testlab.GB, Imported: time.Now().AddDate(0, 0, -1)},
		}},
		testlab.Show{Title: "Firefly", Year: 2024, Added: old, Seasons: []testlab.Season{
			{Number: 1, Episodes: 1, EpisodeSize: 10 * testlab.GB},
		}},
	)})
	p, reg := connectLab(t, lab, db.ModeAuto)
	id := integrationNamed(t, reg, "sonarr").ID
	if _, err := reg.Rules.Create(db.CustomRule{
		IntegrationID: &id, Field: "timeinlibrary", Operator: "in_last", Value: "30", Effect: "always_keep", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	return p, reg, lab
}

// failFilesOfFirstShow makes the given number of requests for the episode files of the
// first show fail. A deletion sends the same request.
func failFilesOfFirstShow(lab *testlab.Lab, times int64) {
	var failed atomic.Int64
	lab.FailRequests(func(r testlab.Request) bool {
		return strings.HasSuffix(r.URI, "/episodefile?seriesId=1") && failed.Add(1) <= times
	})
}

func TestLab_NewSeasonIsKeptIfItsFilesCannotBeRead(t *testing.T) {
	for _, showLevelOnly := range []bool{false, true} {
		for _, fails := range []bool{false, true} {
			name := map[bool]string{false: "season", true: "whole show"}[showLevelOnly] +
				map[bool]string{false: ", files listed", true: ", request fails"}[fails]
			t.Run(name, func(t *testing.T) {
				p, reg, lab := setUpNewSeason(t)
				if err := reg.DB.Model(&db.IntegrationConfig{}).Where("name = ?", "sonarr").Update("show_level_only", showLevelOnly).Error; err != nil {
					t.Fatal(err)
				}
				if fails {
					failFilesOfFirstShow(lab, 1)
				}
				p.poll()
				settle(t, reg)

				lab.FailRequests(nil)
				left := mediaIDs(t, reg, "sonarr")
				if !left["1-s1"] {
					t.Error("the new season was deleted")
				}
				if left["2-s1"] {
					t.Error("the old show was kept, but one failure must not stop the cleanup")
				}
			})
		}
	}
}

// A collection can contain the show that was left out, and a rule may protect it.
func TestLab_UnreadableShowPausesCollectionDeletion(t *testing.T) {
	for _, collectionDeletion := range []bool{true, false} {
		p, reg, lab := setupLab(t, "shared-disk", db.ModeAuto)
		server := setUpFavorites(t, reg, collectionDeletion)
		server.collection = append(server.collection, integrations.NewTMDbKey(integrations.MediaTypeShow, 3002))
		failFilesOfFirstShow(lab, math.MaxInt64)
		if collectionDeletion {
			wantPaused(t, p, reg, lab)
			continue
		}
		p.poll()
		settle(t, reg)
		if theGroup(t, reg).Paused() || len(lab.Requests(testlab.Changes)) == 0 {
			t.Error("the cleanup was held back, although no collection is deleted")
		}
	}
}

// Before the first run, the preview loads the library itself.
func TestLab_PreviewLeavesOutAnUnreadableShow(t *testing.T) {
	_, reg, lab := setUpNewSeason(t)
	failFilesOfFirstShow(lab, 1)
	library, err := reg.Preview.Library()
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(library.Items))
	for _, item := range library.Items {
		ids = append(ids, item.ExternalID)
	}
	missing := integrations.MissingData{IntegrationID: integrationNamed(t, reg, "sonarr").ID, Kind: integrations.DataMedia}
	if !slices.Equal(ids, []string{"2-s1", "2"}) || !slices.Contains(library.Missing, missing) {
		t.Errorf("items = %v, missing = %+v; want only the second show, and the media reported as missing", ids, library.Missing)
	}
}
