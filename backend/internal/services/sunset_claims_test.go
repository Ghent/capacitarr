package services

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"
	"gorm.io/gorm"

	"capacitarr/internal/config"
	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
	"capacitarr/internal/testlab"
	"capacitarr/internal/testlab/labtest"
)

// sunsetClaimsFixture is a registry with one due sunset item, "Serenity", on a
// fake Radarr server that counts deletions.
type sunsetClaimsFixture struct {
	reg     *Registry
	db      *gorm.DB
	hold    db.SunsetQueueItem
	deletes atomic.Int32
	status  atomic.Int32 // response to deletions

	otherApp, otherGroup uint // see seedOthers

	onDelete func() // runs while Radarr handles a deletion
}

func newSunsetClaimsFixture(t *testing.T) *sunsetClaimsFixture {
	t.Helper()
	integrations.RegisterAllFactories()
	database, bus, _ := setupSunsetTest(t)
	f := &sunsetClaimsFixture{db: database}
	f.status.Store(http.StatusOK)
	radarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v3/moviefile" {
			_, _ = w.Write([]byte(`[{"id":1,"movieId":7}]`))
			return
		}
		if r.Method == http.MethodDelete && r.URL.Path == "/api/v3/movie/7" {
			return
		}
		if r.Method == http.MethodDelete {
			f.deletes.Add(1)
			if f.onDelete != nil {
				f.onDelete()
			}
			w.WriteHeader(int(f.status.Load()))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(radarr.Close)

	f.reg = NewRegistry(database, bus, &config.Config{Database: filepath.Join(t.TempDir(), "test.db")})
	if err := database.Model(&db.PreferenceSet{}).Where("id = 1").Update("deletions_enabled", true).Error; err != nil {
		t.Fatalf("enable deletions: %v", err)
	}
	integration := db.IntegrationConfig{Type: "radarr", Name: "Radarr", URL: radarr.URL, APIKey: "key", Enabled: true}
	group := db.DiskGroup{MountPath: "/mnt/sunset-claims", Mode: db.ModeSunset}
	for _, row := range []any{&integration, &group} {
		if err := database.Create(row).Error; err != nil {
			t.Fatalf("seed %T: %v", row, err)
		}
	}
	f.hold = db.SunsetQueueItem{
		MediaName: "Serenity", MediaType: "movie", IntegrationID: integration.ID, ExternalID: "7",
		DiskGroupID: group.ID, SizeBytes: 100, DeletionDate: time.Now().UTC().AddDate(0, 0, -1),
	}
	if err := database.Create(&f.hold).Error; err != nil {
		t.Fatalf("seed hold: %v", err)
	}
	return f
}

// seedOthers adds an app and a disk group that the hold does not belong to.
func (f *sunsetClaimsFixture) seedOthers(t *testing.T) {
	t.Helper()
	app := db.IntegrationConfig{Type: "radarr", Name: "Radarr 4K", URL: "http://radarr-4k:7878", APIKey: "key"}
	group := db.DiskGroup{MountPath: "/mnt/other", Mode: db.ModeAuto}
	for _, row := range []any{&app, &group} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatalf("seed %T: %v", row, err)
		}
	}
	f.otherApp, f.otherGroup = app.ID, group.ID
}

func (f *sunsetClaimsFixture) deps() SunsetDeps {
	return SunsetDeps{Deletion: f.reg.Deletion, Settings: f.reg.Settings}
}

// handOff reviews the holds, as a run does, and returns how many it queued.
func (f *sunsetClaimsFixture) handOff(t *testing.T) int {
	t.Helper()
	return reviewUnchanged(t, f.reg.Sunset, f.hold.DiskGroupID, f.deps()).Queued
}

// run starts the worker with the given grace period and waits for one job.
func (f *sunsetClaimsFixture) run(t *testing.T, act func()) {
	t.Helper()
	f.reg.Deletion.SetTestPace(rate.NewLimiter(rate.Inf, 1), 100*time.Millisecond)
	f.reg.Deletion.Start()
	defer f.reg.Deletion.Stop()
	if n := f.handOff(t); n != 1 {
		t.Fatalf("handed off %d items, want 1", n)
	}
	act()
	deadline := time.Now().Add(5 * time.Second)
	for f.reg.Deletion.Processed()+f.reg.Deletion.Failed() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("job was not processed")
		}
		time.Sleep(time.Millisecond)
	}
}

// current returns the hold, or nil if it was removed.
func (f *sunsetClaimsFixture) current(t *testing.T) *db.SunsetQueueItem {
	t.Helper()
	var items []db.SunsetQueueItem
	if err := f.db.Find(&items).Error; err != nil {
		t.Fatalf("load holds: %v", err)
	}
	if len(items) == 0 {
		return nil
	}
	return &items[0]
}

func TestSunsetClaims_QueueOutcomes(t *testing.T) {
	groupID := func(f *sunsetClaimsFixture) *uint { return &f.hold.DiskGroupID }
	tests := []struct {
		name     string
		act      func(*testing.T, *sunsetClaimsFixture)
		wantKept bool // the hold stays and the next scan retries it
		deletes  int32
	}{
		{"deleted", func(*testing.T, *sunsetClaimsFixture) {}, false, 1},
		{"deletion fails", func(_ *testing.T, f *sunsetClaimsFixture) {
			f.status.Store(http.StatusInternalServerError)
		}, true, 1},
		{"cancelled in the deletion queue", func(t *testing.T, f *sunsetClaimsFixture) {
			if !f.reg.Deletion.CancelDeletion(groupID(f), f.hold.IntegrationID, f.hold.ExternalID) {
				t.Error("item is not queued")
			}
		}, false, 0},
		{"snoozed", func(t *testing.T, f *sunsetClaimsFixture) {
			if _, err := f.reg.Deletion.SnoozeDeletionItem(groupID(f), f.hold.IntegrationID, f.hold.ExternalID); err != nil {
				t.Errorf("snooze: %v", err)
			}
		}, false, 0},
		{"deletion queue cleared", func(_ *testing.T, f *sunsetClaimsFixture) {
			f.reg.Deletion.ClearQueue()
		}, false, 0},
		{"deletions turned off", func(t *testing.T, f *sunsetClaimsFixture) {
			prefs, err := f.reg.Settings.GetPreferences()
			if err != nil {
				t.Fatalf("preferences: %v", err)
			}
			prefs.DeletionsEnabled = false
			if _, err := f.reg.Settings.UpdatePreferences(prefs); err != nil {
				t.Errorf("turn off deletions: %v", err)
			}
		}, true, 0},
		{"cancelled in the sunset queue", func(t *testing.T, f *sunsetClaimsFixture) {
			if err := f.reg.Sunset.Cancel(f.hold.ID, f.deps()); err != nil {
				t.Errorf("cancel: %v", err)
			}
		}, false, 0},
		{"sunset queue cleared", func(t *testing.T, f *sunsetClaimsFixture) {
			if n, err := f.reg.Sunset.CancelAll(f.deps()); err != nil || n != 1 {
				t.Errorf("CancelAll = %d, %v", n, err)
			}
		}, false, 0},
		{"hold removed without telling the deletion queue", func(t *testing.T, f *sunsetClaimsFixture) {
			if err := f.reg.Sunset.Cancel(f.hold.ID, SunsetDeps{}); err != nil {
				t.Errorf("cancel: %v", err)
			}
		}, false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSunsetClaimsFixture(t)
			f.run(t, func() { tt.act(t, f) })

			if got := f.deletes.Load(); got != tt.deletes {
				t.Errorf("%d deletions sent to Radarr, want %d", got, tt.deletes)
			}
			hold := f.current(t)
			if (hold != nil) != tt.wantKept {
				t.Fatalf("hold kept = %v, want %v", hold != nil, tt.wantKept)
			}
			if hold == nil {
				return
			}
			if hold.ExpiredAt != nil || hold.Status != db.SunsetStatusPending {
				t.Errorf("hold is still claimed: %+v", hold)
			}
			if n := f.handOff(t); n != 1 {
				t.Errorf("next scan queued %d items, want a retry", n)
			}
		})
	}
}

func TestSunsetClaims_RecoverAfterCrash(t *testing.T) {
	claimed := time.Now().UTC().Add(-time.Hour)
	tests := []struct {
		name        string
		action      string // of an earlier deletion attempt, if any
		attemptedAt time.Time
		wantRemoved bool
		wantFresh   bool // full countdown instead of a retry on the next scan
	}{
		{name: "still queued"},
		{name: "deletion had started", action: db.ActionPendingDelete, attemptedAt: claimed.Add(time.Minute), wantFresh: true},
		{name: "deletion had finished", action: db.ActionDeleted, attemptedAt: claimed.Add(time.Minute), wantRemoved: true},
		{name: "deletion had failed", action: db.ActionFailed, attemptedAt: claimed.Add(time.Minute)},
		{name: "attempt belongs to an earlier claim", action: db.ActionPendingDelete, attemptedAt: claimed.Add(-time.Minute)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSunsetClaimsFixture(t)
			if err := f.db.Model(&f.hold).Updates(map[string]any{"expired_at": claimed, "status": db.SunsetStatusExpired}).Error; err != nil {
				t.Fatalf("claim: %v", err)
			}
			for _, action := range slices.Compact([]string{db.ActionPendingDelete, tt.action}) {
				if tt.action == "" {
					break
				}
				if err := f.db.Create(&db.AuditLogEntry{
					MediaName: "Serenity", MediaType: "movie", Action: action, CreatedAt: tt.attemptedAt,
					DiskGroupID: &f.hold.DiskGroupID, IntegrationID: &f.hold.IntegrationID, ExternalID: f.hold.ExternalID,
				}).Error; err != nil {
					t.Fatalf("seed audit entry: %v", err)
				}
			}

			if n, err := f.reg.Sunset.RecoverClaims(30); err != nil || n != 1 {
				t.Fatalf("RecoverClaims = %d, %v", n, err)
			}

			hold := f.current(t)
			if tt.wantRemoved {
				if hold != nil {
					t.Error("hold of deleted media is still there")
				}
				return
			}
			if hold == nil || hold.ExpiredAt != nil || hold.Status != db.SunsetStatusPending {
				t.Fatalf("hold was not released: %+v", hold)
			}
			if fresh := hold.DeletionDate.After(time.Now().AddDate(0, 0, 29)); fresh != tt.wantFresh {
				t.Errorf("fresh countdown = %v, want %v", fresh, tt.wantFresh)
			}
		})
	}
}

// All deletions store their app and ID, so RecoverClaims must not take another one for
// the deletion of the hold.
func TestSunsetClaims_RecoverIgnoresOtherDeletions(t *testing.T) {
	claimed := time.Now().UTC().Add(-time.Hour)
	after := claimed.Add(time.Minute)
	tests := []struct {
		name  string
		other func(f *sunsetClaimsFixture, e *db.AuditLogEntry)
	}{
		{"same ID in another app", func(f *sunsetClaimsFixture, e *db.AuditLogEntry) {
			e.IntegrationID = &f.otherApp
		}},
		{"same item in another disk group", func(f *sunsetClaimsFixture, e *db.AuditLogEntry) {
			e.DiskGroupID = &f.otherGroup
		}},
		{"deleted by the user without a disk group", func(_ *sunsetClaimsFixture, e *db.AuditLogEntry) {
			e.DiskGroupID, e.Trigger = nil, db.TriggerUser
		}},
		{"another item with the same title", func(_ *sunsetClaimsFixture, e *db.AuditLogEntry) {
			e.ExternalID = "8"
		}},
		{"same item before the claim", func(_ *sunsetClaimsFixture, e *db.AuditLogEntry) {
			e.CreatedAt, e.Trigger = claimed.Add(-time.Minute), db.TriggerUser
		}},
	}
	for _, tt := range tests {
		for _, action := range []string{db.ActionDeleted, db.ActionPendingDelete, db.ActionFailed} {
			for _, interrupted := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/interrupted=%v", tt.name, action, interrupted), func(t *testing.T) {
					f := newSunsetClaimsFixture(t)
					f.seedOthers(t)
					if err := f.db.Model(&f.hold).Updates(map[string]any{"expired_at": claimed, "status": db.SunsetStatusExpired}).Error; err != nil {
						t.Fatalf("claim: %v", err)
					}
					own := db.AuditLogEntry{
						MediaName: "Serenity", MediaType: "movie", Action: db.ActionPendingDelete, CreatedAt: after, Trigger: db.TriggerEngine,
						DiskGroupID: &f.hold.DiskGroupID, IntegrationID: &f.hold.IntegrationID, ExternalID: f.hold.ExternalID,
					}
					// Another item can be deleted after this one. The same item cannot.
					other := own
					other.Action, other.CreatedAt = action, after.Add(time.Minute)
					tt.other(f, &other)
					entries := []*db.AuditLogEntry{&other}
					if interrupted {
						entries = append(entries, &own)
						if other.CreatedAt.After(own.CreatedAt) {
							slices.Reverse(entries)
						}
					}
					for _, e := range entries {
						if err := f.db.Create(e).Error; err != nil {
							t.Fatalf("seed audit entry: %v", err)
						}
					}

					if n, err := f.reg.Sunset.RecoverClaims(30); err != nil || n != 1 {
						t.Fatalf("RecoverClaims = %d, %v", n, err)
					}

					hold := f.current(t)
					if hold == nil || hold.ExpiredAt != nil || hold.Status != db.SunsetStatusPending {
						t.Fatalf("hold was not released: %+v", hold)
					}
					if fresh := hold.DeletionDate.After(time.Now().AddDate(0, 0, 29)); fresh != interrupted {
						t.Errorf("fresh countdown = %v, want %v", fresh, interrupted)
					}
				})
			}
		}
	}
}

// Uses what the deletion queue really writes: the user deletes an item, the app gets it
// again, and Capacitarr stops while the new one is queued from sunset mode.
func TestSunsetClaims_RecoverAfterUserDeletedTheSameItem(t *testing.T) {
	f := newSunsetClaimsFixture(t)
	setMode := func(mode string) {
		if err := f.db.Model(&db.DiskGroup{}).Where("id = ?", f.hold.DiskGroupID).Update("mode", mode).Error; err != nil {
			t.Fatalf("set mode: %v", err)
		}
	}
	setMode(db.ModeAuto)
	if err := f.db.Create(&db.DiskGroupIntegration{DiskGroupID: f.hold.DiskGroupID, IntegrationID: f.hold.IntegrationID}).Error; err != nil {
		t.Fatalf("link app: %v", err)
	}
	f.reg.Deletion.SetTestPace(rate.NewLimiter(rate.Inf, 1), 0)
	f.reg.Deletion.Start()
	result, err := f.reg.Deletion.QueueManual([]ManualDeleteRequest{{
		MediaName: "Serenity", MediaType: "movie", IntegrationID: f.hold.IntegrationID, ExternalID: f.hold.ExternalID, SizeBytes: 100,
	}}, f.reg.Approval)
	if err != nil || result.Queued != 1 {
		t.Fatalf("QueueManual = %+v, %v", result, err)
	}
	for deadline := time.Now().Add(5 * time.Second); f.reg.Deletion.Processed() < 1; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("job was not processed")
		}
	}
	f.reg.Deletion.Stop()
	var entry db.AuditLogEntry
	if err := f.db.Where("action = ?", db.ActionDeleted).First(&entry).Error; err != nil {
		t.Fatalf("load audit entry: %v", err)
	}
	if entry.ExternalID != f.hold.ExternalID || entry.DiskGroupID == nil || *entry.DiskGroupID != f.hold.DiskGroupID {
		t.Fatalf("entry does not look like the hold, so this test proves nothing: %+v", entry)
	}

	setMode(db.ModeSunset)
	if claimed, err := f.reg.Sunset.claimExpired(f.hold.ID); err != nil || !claimed {
		t.Fatalf("claim = %v, %v", claimed, err)
	}
	if n, err := f.reg.Sunset.RecoverClaims(30); err != nil || n != 1 {
		t.Fatalf("RecoverClaims = %d, %v", n, err)
	}
	hold := f.current(t)
	if hold == nil || hold.ExpiredAt != nil || !hold.DeletionDate.Equal(f.hold.DeletionDate) {
		t.Errorf("the user's deletion was taken for the one of the hold: %+v", hold)
	}
}

// RecoverClaims can only recognize an interrupted deletion if the worker's audit
// entry carries the hold identity.
func TestSunsetClaims_DeletionAuditHasIdentity(t *testing.T) {
	f := newSunsetClaimsFixture(t)
	f.run(t, func() {})
	var entry db.AuditLogEntry
	if err := f.db.Where("action = ?", db.ActionDeleted).First(&entry).Error; err != nil {
		t.Fatalf("load audit entry: %v", err)
	}
	if entry.IntegrationID == nil || *entry.IntegrationID != f.hold.IntegrationID || entry.ExternalID != f.hold.ExternalID {
		t.Errorf("audit entry has no identity: %+v", entry)
	}
}

// Uses the registry's own wiring, because the deletion queue cannot restore
// labels and posters by itself.
func TestSunsetClaims_DeletionQueueCancelRestoresLabelAndPoster(t *testing.T) {
	f := newSunsetClaimsFixture(t)
	plex := testlab.Entry{Name: "plex", Service: testlab.NewPlex(testlab.PlexLibrary{
		Title: "Movies", Type: "movie",
		Items: []testlab.PlexItem{{Title: "Serenity", Year: 2005, TmdbID: 16320, Labels: []string{"Keep", "capacitarr-sunset"}}},
	})}
	url := labtest.Start(t, testlab.New(plex)) + plex.Path()
	state := func() testlab.PlexState { return plex.Service.(*testlab.Plex).State("Serenity", 2005) }
	if err := integrations.NewPlexClient(url, testlab.APIKey).UploadPosterImage(state().RatingKey, []byte("overlay"), "image/jpeg"); err != nil {
		t.Fatalf("upload overlay: %v", err)
	}

	tmdbID := 16320
	server := db.IntegrationConfig{Type: "plex", Name: "Plex", URL: url, APIKey: testlab.APIKey, Enabled: true}
	if err := f.db.Create(&server).Error; err != nil {
		t.Fatalf("seed Plex: %v", err)
	}
	if err := f.reg.Mapping.BulkUpsert([]db.MediaServerMapping{
		{TmdbID: tmdbID, IntegrationID: server.ID, NativeID: state().RatingKey, MediaType: "movie", Title: "Serenity"},
	}); err != nil {
		t.Fatalf("seed mapping: %v", err)
	}
	if err := f.db.Model(&f.hold).Updates(map[string]any{
		"tmdb_id": tmdbID, "label_applied": true, "poster_overlay_active": true,
	}).Error; err != nil {
		t.Fatalf("mark hold: %v", err)
	}

	f.run(t, func() { f.reg.Deletion.ClearQueue() })

	if f.current(t) != nil {
		t.Error("hold was not removed")
	}
	if got := state().Labels; !slices.Equal(got, []string{"Keep"}) {
		t.Errorf("labels = %q, want only the user's own", got)
	}
	if got := state(); string(got.Poster) != "The poster of Serenity" || got.PosterLocked {
		t.Errorf("poster = %q, locked %v, want the one before the overlay, unlocked", got.Poster, got.PosterLocked)
	}
}

func TestSunsetClaims_RescheduleQueuedDeletion(t *testing.T) {
	f := newSunsetClaimsFixture(t)
	newDate := time.Now().UTC().AddDate(0, 0, 30)
	f.run(t, func() {
		if _, err := f.reg.Sunset.Reschedule(f.hold.ID, newDate, f.deps()); err != nil {
			t.Errorf("Reschedule: %v", err)
		}
	})

	if n := f.deletes.Load(); n != 0 {
		t.Fatalf("%d deletions sent to Radarr after rescheduling", n)
	}
	hold := f.current(t)
	if hold == nil || hold.ExpiredAt != nil || hold.Status != db.SunsetStatusPending || !hold.DeletionDate.Equal(newDate) {
		t.Fatalf("hold does not wait for its new date: %+v", hold)
	}
	if n := f.handOff(t); n != 0 {
		t.Errorf("scan queued %d items before the new date", n)
	}

	// The cancelled job must not affect the deletion on the new date.
	if err := f.db.Model(hold).Update("deletion_date", time.Now().UTC().Add(-time.Hour)).Error; err != nil {
		t.Fatalf("reach new date: %v", err)
	}
	if n := f.handOff(t); n != 1 {
		t.Errorf("scan queued %d items on the new date, want 1", n)
	}
	if f.reg.Deletion.IsCancelled(&hold.DiskGroupID, hold.IntegrationID, hold.ExternalID) {
		t.Error("deletion on the new date is already cancelled")
	}
}

// A job can be handed over without the reschedule seeing it in the queue.
func TestSunsetClaims_RescheduleDuringHandoff(t *testing.T) {
	f := newSunsetClaimsFixture(t)
	f.run(t, func() {
		if _, err := f.reg.Sunset.Reschedule(f.hold.ID, time.Now().UTC().AddDate(0, 0, 30), SunsetDeps{}); err != nil {
			t.Errorf("Reschedule: %v", err)
		}
	})
	if n := f.deletes.Load(); n != 0 {
		t.Errorf("%d deletions sent to Radarr after rescheduling", n)
	}
	if f.current(t) == nil {
		t.Error("hold was removed")
	}
}

func TestSunsetClaims_RescheduleTooLate(t *testing.T) {
	for name, status := range map[string]int{"deletion succeeds": http.StatusOK, "deletion fails": http.StatusInternalServerError} {
		t.Run(name, func(t *testing.T) {
			f := newSunsetClaimsFixture(t)
			f.status.Store(int32(status)) //nolint:gosec // HTTP status codes fit
			newDate := time.Now().UTC().AddDate(0, 0, 30)
			f.onDelete = func() {
				if _, err := f.reg.Sunset.Reschedule(f.hold.ID, newDate, f.deps()); !errors.Is(err, ErrSunsetDeleting) {
					t.Errorf("Reschedule during the deletion = %v, want ErrSunsetDeleting", err)
				}
			}
			f.run(t, func() {})

			hold := f.current(t)
			if status == http.StatusOK {
				if hold != nil {
					t.Error("hold of deleted media is still there")
				}
				return
			}
			if hold == nil || hold.ExpiredAt != nil || !hold.DeletionDate.Equal(newDate) {
				t.Errorf("after a failed deletion, hold = %+v, want it to wait for the new date", hold)
			}
		})
	}
}
