package poller

import (
	"slices"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"capacitarr/internal/db"
	"capacitarr/internal/services"
	"capacitarr/internal/testlab"
)

// These tests cover how sunset mode counts the items that are already on the countdown
// (#198), and those that it cannot delete right now (#199).

func addHold(t *testing.T, s skipLab, title, externalID string, size int64) {
	t.Helper()
	if err := s.reg.DB.Create(&db.SunsetQueueItem{
		MediaName: title, MediaType: "movie", IntegrationID: integrationNamed(t, s.reg, "radarr").ID, ExternalID: externalID,
		SizeBytes: size, Score: 0.01, DiskGroupID: s.group.ID, Trigger: db.TriggerEngine,
		Status: db.SunsetStatusPending, DeletionDate: time.Now().UTC().AddDate(0, 0, 30),
	}).Error; err != nil {
		t.Fatal(err)
	}
}

func waitingTitles(t *testing.T, reg *services.Registry) []string {
	t.Helper()
	titles := []string{}
	if err := reg.DB.Model(&db.SunsetQueueItem{}).Where("status = ?", db.SunsetStatusPending).Pluck("media_name", &titles).Error; err != nil {
		t.Fatal(err)
	}
	slices.Sort(titles)
	return titles
}

// The scores can change during a countdown. The waiting item is still deleted at its
// end, so nothing has to go in addition.
func TestLab_WaitingItemThatDropsDownTheListCounts(t *testing.T) {
	s := setUpSkipLab(t, db.ModeSunset, false)
	s.run(t)
	s.wantSelected(t, "Serenity")

	addMovieRule(t, s.reg, "title", "==", "Serenity 2", "prefer_remove")
	for range 2 {
		s.run(t)
		s.wantSelected(t, "Serenity")
	}
	if got := s.shortfalls(); len(got) != 0 {
		t.Errorf("reported %q, but the waiting movie frees enough", got)
	}
}

// Only the space that the waiting items do not free is still needed.
func TestLab_WaitingItemsCountTowardTheSpaceNeeded(t *testing.T) {
	for name, tt := range map[string]struct {
		title, externalID string // The waiting movie
		size              int64
		first             string // The movie at the top of the list
		want              []string
	}{
		"last on the list":  {"Serenity 4", "4", 7 * testlab.GB, "Serenity 3", []string{"Serenity 3", "Serenity 4"}}, // Exactly 15 GB
		"first on the list": {"Serenity 2", "2", 10 * testlab.GB, "Serenity 2", []string{"Serenity", "Serenity 2"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := setUpSkipLab(t, db.ModeSunset, false)
			addHold(t, s, tt.title, tt.externalID, tt.size)
			addMovieRule(t, s.reg, "title", "==", tt.first, "prefer_remove")
			for range 2 {
				s.run(t)
				s.wantSelected(t, tt.want...)
			}
		})
	}
}

// If an app does not answer, its waiting items are not on the list at all.
func TestLab_WaitingItemsOfAnAppThatIsDownCount(t *testing.T) {
	p, reg, lab := setupLab(t, "shared-disk", db.ModeDryRun)
	group := onlyDiskGroup(t, p, reg)
	waitForEmptyQueue(t, reg)
	sunsetPct := 80.0 // The disk is 90% full, so 100 GB must go
	if _, err := reg.DiskGroup.UpdateThresholds(group.ID, 95, 85, nil, db.ModeSunset, &sunsetPct); err != nil {
		t.Fatal(err)
	}
	p.poll() // Only now, the shows are known to be on a sunset disk
	want := waitingTitles(t, reg)
	if !slices.Contains(want, "Firefly") {
		t.Fatalf("%q are waiting without a show, so this test proves nothing", want)
	}

	lab.FailRequests(func(r testlab.Request) bool { return r.Service == "sonarr" })
	for range 2 {
		p.poll()
		if got := waitingTitles(t, reg); !slices.Equal(got, want) {
			t.Errorf("%q are waiting while Sonarr is down, want %q as before", got, want)
		}
	}
}

// Items that will not be deleted free nothing, so others have to go.
func TestLab_WaitingItemsThatAreNotDeletedDoNotCount(t *testing.T) {
	for name, tt := range map[string]struct {
		setUp func(t *testing.T, s skipLab)
		want  []string
	}{
		"gone from the app": {func(t *testing.T, s skipLab) {
			addHold(t, s, "Gone", "99", 50*testlab.GB)
		}, []string{"Gone", "Serenity"}},
		"snoozed": {func(t *testing.T, s skipLab) {
			addHold(t, s, "Serenity", "1", 16*testlab.GB)
			s.snooze(t, "Serenity", "1")
		}, []string{"Serenity", "Serenity 2", "Serenity 3"}},
		"protected, without rescoring": {func(t *testing.T, s skipLab) {
			addHold(t, s, "Serenity", "1", 16*testlab.GB)
			addMovieRule(t, s.reg, "title", "==", "Serenity", "always_keep")
			if err := s.reg.DB.Model(&db.PreferenceSet{}).Where("id = 1").Update("sunset_rescore_enabled", false).Error; err != nil {
				t.Fatal(err)
			}
		}, []string{"Serenity", "Serenity 2", "Serenity 3"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := setUpSkipLab(t, db.ModeSunset, false)
			tt.setUp(t, s)
			for range 2 {
				s.run(t)
				s.wantSelected(t, tt.want...)
			}
		})
	}
}

// A waiting item can only be deleted once an earlier job for it is finished. Until
// then, nothing else may go instead, because the next run deletes the waiting item.
func TestLab_NothingElseIsDeletedForABusyItem(t *testing.T) {
	s := setUpSkipLab(t, db.ModeDryRun, false)
	s.reg.Deletion.SetTestPace(rate.NewLimiter(rate.Inf, 1), 2*time.Second)
	s.p.poll()
	if s.reg.Deletion.QueueLen() == 0 {
		t.Fatal("the dry run queued nothing, so this test proves nothing")
	}
	// The disk is 90% full, which is critical now. 15 GB must go.
	sunsetPct := 74.5
	if _, err := s.reg.DiskGroup.UpdateThresholds(s.group.ID, 85, 75, nil, db.ModeSunset, &sunsetPct); err != nil {
		t.Fatal(err)
	}

	s.shortfalls() // Ignore those of the setup
	s.p.poll()
	if got := waitingTitles(t, s.reg); !slices.Equal(got, []string{"Serenity"}) {
		t.Fatalf("%q are waiting, want only Serenity, which is still in the queue from the dry run", got)
	}
	const message = "Could not free enough on /movies: 15.0 GB more needed (skipped: 0, failed: 1)"
	if got := s.shortfalls(); len(got) != 1 || got[0] != message {
		t.Errorf("reported %q, want %q", got, message)
	}
	settle(t, s.reg)
	if got := s.lab.Requests(testlab.Changes); len(got) != 0 {
		t.Fatalf("deleted %+v instead of the waiting movie", got)
	}

	s.reg.Deletion.SetTestPace(rate.NewLimiter(rate.Inf, 1), 0)
	s.p.poll()
	settle(t, s.reg)
	left := mediaIDs(t, s.reg, "radarr")
	if left["1"] || !left["2"] || !left["3"] || !left["4"] {
		t.Errorf("the movies %v are left, want all but Serenity", left)
	}
}
