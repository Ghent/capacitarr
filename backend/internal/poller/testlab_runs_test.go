package poller

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"capacitarr/internal/db"
	"capacitarr/internal/services"
	"capacitarr/internal/testlab"
)

// These tests cover what a run is allowed to do while media is still being deleted (#177).

// settle waits until the queue is empty and no app deletes anything anymore.
func settle(t *testing.T, reg *services.Registry) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	used, since := usedOnLab(t, reg), time.Now()
	for time.Since(since) < 300*time.Millisecond {
		if time.Now().After(deadline) {
			t.Fatal("the deletions did not finish")
		}
		time.Sleep(20 * time.Millisecond)
		if now := usedOnLab(t, reg); now != used || reg.Deletion.QueueLen() > 0 || reg.Deletion.CurrentlyDeleting() != "" {
			used, since = now, time.Now()
		}
	}
}

// wantTargetReachedOnce fails if the shared disk is above its target of 750 GB, or so
// far below it that even the largest item (110 GB) was deleted without need.
func wantTargetReachedOnce(t *testing.T, reg *services.Registry) {
	t.Helper()
	if left := usedOnLab(t, reg) / testlab.GB; left > 750 || left <= 640 {
		t.Errorf("%d GB left in use, want just under 750", left)
	}
}

func integrationNamed(t *testing.T, reg *services.Registry, name string) db.IntegrationConfig {
	t.Helper()
	configs, err := reg.Integration.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range configs {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no integration %q", name)
	return db.IntegrationConfig{}
}

// mediaIDs returns the external IDs of the movies or shows that an app lists.
func mediaIDs(t *testing.T, reg *services.Registry, app string) map[string]bool {
	t.Helper()
	clients, err := reg.Integration.BuildIntegrationRegistry()
	if err != nil {
		t.Fatal(err)
	}
	items, err := clients.MediaSources()[integrationNamed(t, reg, app).ID].GetMediaItems()
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, item := range items {
		ids[item.ExternalID] = true
	}
	return ids
}

// If the scores change between two runs, the second one prefers other items. It must
// still count what the first one is about to delete.
func TestLab_RunsWithOtherPicksFreeTheSpaceOnce(t *testing.T) {
	p, reg, lab := setupLab(t, "shared-disk", db.ModeAuto)
	reg.Deletion.SetTestPace(rate.NewLimiter(rate.Inf, 1), 500*time.Millisecond)
	for _, factor := range []string{"file_size", "rating"} {
		weights := map[string]int{"file_size": 0, "rating": 0, "watch_history": 0, "last_watched": 0, "time_in_library": 0, "series_status": 0, "request_popularity": 0}
		weights[factor] = 10
		if err := reg.Settings.UpdateFactorWeights(weights); err != nil {
			t.Fatal(err)
		}
		p.poll()
	}
	if len(lab.Requests(testlab.Changes)) != 0 {
		t.Fatal("the runs did not both happen before the first deletion, so this test proves nothing")
	}
	settle(t, reg)
	wantTargetReachedOnce(t, reg)
}

// An app may still be deleting files after the queue is empty. Until they are gone,
// the disk looks too full, so no other run may start.
func TestLab_NoRunWhileAnAppIsStillDeleting(t *testing.T) {
	for _, mode := range []string{db.ModeAuto, db.ModeSunset} {
		t.Run(mode, func(t *testing.T) {
			p, reg, lab := setupLab(t, "shared-disk", mode)
			release := make(chan struct{})
			released := false
			finish := func() {
				if !released {
					released = true
					close(release)
				}
			}
			t.Cleanup(finish) // The lab cannot stop while a request waits
			deleting := make(chan struct{}, 100)
			lab.BeforeDelete(func(string) error { deleting <- struct{}{}; <-release; return nil })
			if mode == db.ModeSunset {
				setUpSunset(t, p, reg)
			}

			p.poll()
			select {
			case <-deleting:
			case <-time.After(10 * time.Second):
				t.Fatal("no deletion started")
			}
			time.Sleep(200 * time.Millisecond) // Time for the queue to go on
			if got := reg.Engine.TriggerRun(); got != services.EngineStatusAlreadyRunning {
				t.Errorf("starting a run during the deletions returned %q, want %q", got, services.EngineStatusAlreadyRunning)
			}
			for range 2 {
				p.poll()
				time.Sleep(100 * time.Millisecond)
			}
			if used := usedOnLab(t, reg); used != 900*testlab.GB {
				t.Fatal("files were deleted too early, so this test proves nothing")
			}
			finish()
			settle(t, reg)
			wantTargetReachedOnce(t, reg)
		})
	}
}

// If an app cannot delete the files, for example because of missing permissions, the
// item must stay in its library and must not be logged as deleted.
func TestLab_FailedDeletionLosesNothing(t *testing.T) {
	p, reg, lab := setupLab(t, "shared-disk", db.ModeAuto)
	lab.BeforeDelete(func(string) error { return errors.New("permission denied") })
	movies, shows := mediaIDs(t, reg, "radarr"), mediaIDs(t, reg, "sonarr")

	p.poll()
	settle(t, reg)

	if len(lab.Requests(testlab.Changes)) == 0 {
		t.Fatal("nothing was deleted, so this test proves nothing")
	}
	if left := mediaIDs(t, reg, "radarr"); len(left) != len(movies) {
		t.Errorf("Radarr lists %d movies, want all %d", len(left), len(movies))
	}
	if left := mediaIDs(t, reg, "sonarr"); len(left) != len(shows) {
		t.Errorf("Sonarr lists %d items, want all %d", len(left), len(shows))
	}
	entries, err := reg.AuditLog.ListRecent(100)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Action == db.ActionDeleted {
			t.Errorf("%q is logged as deleted, but its files are still there", e.MediaName)
		}
	}
}

// holdExpiredMovie adds a hold for the movie Serenity Rising whose countdown is over.
func holdExpiredMovie(t *testing.T, reg *services.Registry, groupID uint, score float64) {
	t.Helper()
	if err := reg.DB.Create(&db.SunsetQueueItem{
		MediaName: "Serenity Rising", MediaType: "movie", IntegrationID: integrationNamed(t, reg, "radarr").ID,
		ExternalID: "4", SizeBytes: 50 * testlab.GB, Score: score, DiskGroupID: groupID, Trigger: db.TriggerEngine,
		Status: db.SunsetStatusPending, DeletionDate: time.Now().UTC().AddDate(0, 0, -1),
	}).Error; err != nil {
		t.Fatal(err)
	}
}

// The countdown is a promise, so an expired item goes even if the disk is not full.
func TestLab_RunDeletesExpiredSunsetItems(t *testing.T) {
	p, reg, lab := setupLab(t, "shared-disk", db.ModeSunset)
	group := onlyDiskGroup(t, p, reg)
	sunsetPct := 95.0 // The disk is 90% full
	if _, err := reg.DiskGroup.UpdateThresholds(group.ID, 99, 97, nil, db.ModeSunset, &sunsetPct); err != nil {
		t.Fatal(err)
	}
	holdExpiredMovie(t, reg, group.ID, 0.01)

	p.poll()
	settle(t, reg)

	if mediaIDs(t, reg, "radarr")["4"] {
		t.Error("the expired movie was not deleted")
	}
	if used := usedOnLab(t, reg) / testlab.GB; used != 850 {
		t.Errorf("%d GB in use, want 850: %+v", used, lab.Requests(testlab.Changes))
	}
}

// Much can change during a countdown, or while Capacitarr is not running. An expired
// item is checked again, and stays if it would not be picked anymore. The disk is
// above critical here, which must not matter.
func TestLab_RunKeepsExpiredSunsetItemsThatChanged(t *testing.T) {
	for _, tt := range []struct {
		name   string
		score  float64 // When the countdown started
		change func(t *testing.T, reg *services.Registry, group db.DiskGroup)
		keep   bool
	}{
		{"unchanged", 0.01, func(*testing.T, *services.Registry, db.DiskGroup) {}, false},
		{"protected by a rule", 0.01, func(t *testing.T, reg *services.Registry, _ db.DiskGroup) {
			radarr := integrationNamed(t, reg, "radarr").ID
			if _, err := reg.Rules.Create(db.CustomRule{IntegrationID: &radarr, Field: "title", Operator: "==", Value: "Serenity Rising", Effect: "always_keep"}); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"snoozed", 0.01, func(t *testing.T, reg *services.Registry, group db.DiskGroup) {
			if _, err := reg.Approval.CreateSnoozedEntry("Serenity Rising", "movie", integrationNamed(t, reg, "radarr").ID, "4", &group.ID, 24); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"score dropped by more than half", 1000, func(*testing.T, *services.Registry, db.DiskGroup) {}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p, reg, _ := setupLab(t, "shared-disk", db.ModeSunset)
			group := setUpSunset(t, p, reg)
			holdExpiredMovie(t, reg, group.ID, tt.score)
			tt.change(t, reg, group)

			p.poll()
			settle(t, reg)

			if kept := mediaIDs(t, reg, "radarr")["4"]; kept != tt.keep {
				t.Errorf("the movie was kept: %v, want %v", kept, tt.keep)
			}
			wantTargetReachedOnce(t, reg)
		})
	}
}

// Runs start on startup, on schedule, or when the user asks for one, but never
// because of a saved setting.
func TestLab_SavingSettingsDoesNotStartARun(t *testing.T) {
	p, reg, lab := setupLab(t, "different-disks", db.ModeAuto)
	group := onlyDiskGroup(t, p, reg)
	started := reg.Bus.Subscribe()
	defer reg.Bus.Unsubscribe(started)

	wantNoStart := func(setting string) {
		t.Helper()
		for timeout := time.After(200 * time.Millisecond); ; {
			select {
			case e := <-started:
				if e.EventType() == "manual_run_triggered" {
					t.Errorf("saving %s started a run", setting)
				}
			case <-timeout:
				return
			}
		}
	}
	if _, err := reg.DiskGroup.UpdateThresholds(group.ID, 80, 70, nil, db.ModeAuto, nil); err != nil {
		t.Fatal(err)
	}
	wantNoStart("the thresholds")
	if err := reg.DiskGroup.ChooseDisks(group.ID, map[uint]int{
		integrationNamed(t, reg, "radarr").ID: 1, integrationNamed(t, reg, "sonarr").ID: 1,
	}); err != nil {
		t.Fatal(err)
	}
	wantNoStart("the disks")
	if changes := lab.Requests(func(r testlab.Request) bool { return r.Method == http.MethodDelete }); len(changes) != 0 {
		t.Errorf("saving settings deleted %+v", changes)
	}
}
