package poller

import (
	"strings"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/services"
	"capacitarr/internal/services/approval"
	"capacitarr/internal/testlab"
)

// Files in a recycle bin still take up space, so every run would delete more (#180).
// In these tests, only Radarr has a recycle bin.

// wantPaused runs twice and fails if the disk is not paused or anything is deleted.
func wantPaused(t *testing.T, p *Poller, reg *services.Registry, lab *testlab.Lab) {
	t.Helper()
	before := len(lab.Requests(testlab.Changes))
	for range 2 {
		p.poll()
		waitForEmptyQueue(t, reg)
	}
	groups, err := reg.DiskGroup.List()
	if err != nil || len(groups) == 0 {
		t.Fatalf("disk groups = %+v (error %v), want at least 1", groups, err)
	}
	for _, g := range groups {
		if !g.Paused() {
			t.Errorf("cleanup of %s is not paused", g.DiskID())
		}
	}
	if got := len(lab.Requests(testlab.Changes)); got != before {
		t.Errorf("sent %d deletions, want none", got-before)
	}
}

// Sonarr has no recycle bin, but would have to free the space for both.
func TestLab_RecycleBinPausesTheWholeDisk(t *testing.T) {
	t.Run(db.ModeAuto, func(t *testing.T) {
		p, reg, lab := setupLab(t, "recycle-bin", db.ModeAuto)
		wantPaused(t, p, reg, lab)
	})
	t.Run(db.ModeSunset, func(t *testing.T) {
		p, reg, lab := setupLab(t, "recycle-bin", db.ModeSunset)
		holdExpiredMovie(t, reg, setUpSunset(t, p, reg).ID, 1)
		wantPaused(t, p, reg, lab)
	})
	t.Run(db.ModeApproval, func(t *testing.T) {
		p, reg, lab := setupLab(t, "recycle-bin", db.ModeApproval)
		wantPaused(t, p, reg, lab)
		items, err := reg.Approval.ListPendingForDiskGroup(theGroup(t, reg).ID)
		if err != nil || len(items) != 0 {
			t.Errorf("%d items proposed (error %v), want none", len(items), err)
		}
	})
}

func TestLab_RecycleBinAllowsDryRuns(t *testing.T) {
	p, reg, lab := setupLab(t, "recycle-bin", db.ModeDryRun)
	p.poll()
	settle(t, reg)
	if actions(t, reg)[db.ActionDryDelete] == 0 {
		t.Error("the dry run did nothing")
	}
	setMode(t, reg, db.ModeAuto)
	wantPaused(t, p, reg, lab)
}

// It does not matter which disk the bin is on, because Capacitarr cannot always tell.
func TestLab_RecycleBinPausesEveryDiskOfTheApp(t *testing.T) {
	storage := testlab.Storage{
		Mounts: []testlab.Mount{
			{Path: "/movies", Disk: testlab.NewDisk(100*testlab.GB, 50*testlab.GB)},
			{Path: "/movies-4k", Disk: testlab.NewDisk(100*testlab.GB, 50*testlab.GB)},
			{Path: "/bin", Disk: testlab.NewDisk(100*testlab.GB, 0)},
		},
		RootFolders: []string{"/movies", "/movies-4k"},
		RecycleBin:  "/bin",
	}
	lab := testlab.New(testlab.Entry{Name: "radarr", Service: testlab.NewRadarr(storage,
		testlab.Movie{Title: "Serenity", Year: 2005, Size: 40 * testlab.GB, RootFolder: "/movies"},
		testlab.Movie{Title: "Serenity", Year: 2005, Size: 40 * testlab.GB, RootFolder: "/movies-4k"},
	)})
	p, reg := connectLab(t, lab, db.ModeAuto)
	wantPaused(t, p, reg, lab)
	if groups, err := reg.DiskGroup.List(); err != nil || len(groups) != 2 {
		t.Errorf("%d disk groups (error %v), want 2", len(groups), err)
	}
}

func TestLab_RecycleBinDoesNotPauseOtherDisks(t *testing.T) {
	movies := testlab.Storage{
		Mounts:      []testlab.Mount{{Path: "/movies", Disk: testlab.NewDisk(100*testlab.GB, 50*testlab.GB)}},
		RootFolders: []string{"/movies/library"},
		RecycleBin:  "/movies/.recycle",
	}
	shows := testlab.Storage{Mounts: []testlab.Mount{{Path: "/tv", Disk: testlab.NewDisk(100*testlab.GB, 50*testlab.GB)}}}
	lab := testlab.New(
		testlab.Entry{Name: "radarr", Service: testlab.NewRadarr(movies, testlab.Movie{Title: "Serenity", Year: 2005, Size: 40 * testlab.GB})},
		testlab.Entry{Name: "sonarr", Service: testlab.NewSonarr(shows, testlab.Show{
			Title: "Firefly", Year: 2002, Seasons: []testlab.Season{{Number: 1, Episodes: 4, EpisodeSize: 10 * testlab.GB}},
		})},
	)
	p, reg := connectLab(t, lab, db.ModeAuto)
	p.poll()
	waitForEmptyQueue(t, reg)
	services := map[string]bool{}
	for _, r := range lab.Requests(testlab.Changes) {
		services[r.Service] = true
	}
	if services["radarr"] || !services["sonarr"] {
		t.Errorf("deleted through %v, want only sonarr", services)
	}
}

// Only a run that sees that the bin is off ends the pause.
func TestLab_RecycleBinPauseEndsWithTheBin(t *testing.T) {
	p, reg, lab := setupLab(t, "recycle-bin", db.ModeAuto)
	wantPaused(t, p, reg, lab)
	if err := reg.DiskGroup.ResumeCleanup(theGroup(t, reg).ID); err != nil {
		t.Fatal(err)
	}
	if !theGroup(t, reg).Paused() {
		t.Error("the user could resume although the bin is still on")
	}
	wantPaused(t, p, reg, lab)

	lab.SetRecycleBin("radarr", "")
	p.poll()
	if theGroup(t, reg).Paused() {
		t.Error("still paused although the bin is off")
	}
	settle(t, reg)
	wantTargetReachedOnce(t, reg)
}

// The setting is only read at the start of a run, so the next one pauses.
func TestLab_RecycleBinTurnedOnLater(t *testing.T) {
	p, reg, lab := setupLab(t, "shared-disk", db.ModeDryRun)
	p.poll()
	settle(t, reg)
	setMode(t, reg, db.ModeAuto)
	lab.SetRecycleBin("radarr", "/media/.recycle")
	wantPaused(t, p, reg, lab)
}

func TestLab_UserCanDeleteDespiteARecycleBin(t *testing.T) {
	p, reg, lab := setupLab(t, "recycle-bin", db.ModeAuto)
	wantPaused(t, p, reg, lab)
	before := len(lab.Requests(testlab.Changes))
	result, err := reg.Deletion.QueueManual([]approval.ManualDeleteRequest{{
		MediaName: "Serenity Rising", MediaType: "movie", IntegrationID: integrationNamed(t, reg, "radarr").ID, ExternalID: "4",
	}}, reg.Approval)
	if err != nil || result.Queued != 1 {
		t.Fatalf("QueueManual = %+v, %v", result, err)
	}
	settle(t, reg)
	if len(lab.Requests(testlab.Changes)) == before {
		t.Error("the user's deletion was not sent")
	}
}

// If the app works but does not say whether it has a bin, it may have one.
func TestLab_UnknownRecycleBinPauses(t *testing.T) {
	p, reg, lab := setupLab(t, "shared-disk", db.ModeAuto)
	lab.FailRequests(func(r testlab.Request) bool {
		return r.Service == "radarr" && strings.HasSuffix(r.URI, "/config/mediamanagement")
	})
	wantPaused(t, p, reg, lab)
}

// Nothing is deleted through an app that is offline, so it does not hold back others.
func TestLab_OfflineAppWithARecycleBin(t *testing.T) {
	p, reg, lab := setupLab(t, "recycle-bin", db.ModeAuto)
	lab.FailRequests(func(r testlab.Request) bool { return r.Service == "radarr" })
	p.poll()
	waitForEmptyQueue(t, reg)
	if theGroup(t, reg).Paused() {
		t.Error("paused because of an app that is offline")
	}
	deleted := false
	for _, r := range lab.Requests(testlab.Changes) {
		deleted = deleted || r.Service == "sonarr"
	}
	if !deleted {
		t.Error("nothing was deleted through Sonarr")
	}
}
