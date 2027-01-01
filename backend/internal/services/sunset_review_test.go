package services

import (
	"testing"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/db/dbtest"
	"capacitarr/internal/engine"
	"capacitarr/internal/integrations"
)

// unchangedLibrary is a library in which every held item is as it was at the start of
// its countdown.
func unchangedLibrary(t *testing.T, svc *SunsetService) SunsetCheck {
	t.Helper()
	holds, err := svc.ListAll()
	if err != nil {
		t.Fatal(err)
	}
	check := SunsetCheck{Complete: true}
	for _, h := range holds {
		check.Items = append(check.Items, engine.EvaluatedItem{
			Item: integrations.MediaItem{IntegrationID: h.IntegrationID, ExternalID: h.ExternalID, Type: integrations.MediaType(h.MediaType)}, Score: h.Score,
		})
	}
	return check
}

func reviewUnchanged(t *testing.T, svc *SunsetService, groupID uint, deps SunsetDeps) SunsetReview {
	t.Helper()
	review, err := svc.Review(groupID, unchangedLibrary(t, svc), deps)
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	return review
}

func TestReview(t *testing.T) {
	const expired, waiting = -1, 20
	const deleted, kept, saved = db.SunsetStatusExpired, db.SunsetStatusPending, db.SunsetStatusSaved
	for _, tt := range []struct {
		name    string
		days    int
		rescore bool
		change  func(check *SunsetCheck)
		want    string
		keep    bool // Must not be released early either
	}{
		{"expired", expired, true, func(*SunsetCheck) {}, deleted, false},
		{"waiting", waiting, true, func(*SunsetCheck) {}, kept, false},
		{"score almost halved", expired, true, func(c *SunsetCheck) { c.Items[0].Score = 0.51 }, deleted, false},
		{"score halved", expired, true, func(c *SunsetCheck) { c.Items[0].Score = 0.5 }, saved, true},
		{"score halved without rescoring", expired, false, func(c *SunsetCheck) { c.Items[0].Score = 0.5 }, saved, true},
		{"score halved while waiting", waiting, true, func(c *SunsetCheck) { c.Items[0].Score = 0.5 }, saved, true},
		{"score halved while waiting without rescoring", waiting, false, func(c *SunsetCheck) { c.Items[0].Score = 0.5 }, kept, true},
		{"protected", expired, false, func(c *SunsetCheck) { c.Items[0].IsProtected = true }, saved, true},
		{"snoozed", expired, true, func(c *SunsetCheck) { c.Snoozed = map[string]bool{db.ItemKey(1, "7"): true} }, kept, true},
		{"not in the library", expired, true, func(c *SunsetCheck) { c.Items = nil }, kept, true},
		{"missing data", expired, true, func(c *SunsetCheck) { c.Complete = false }, kept, false},
		{"missing data and halved score", expired, true, func(c *SunsetCheck) { c.Complete = false; c.Items[0].Score = 0.1 }, kept, true},
		{"season is protected", expired, true, func(c *SunsetCheck) {
			c.Items = append(c.Items, engine.EvaluatedItem{IsProtected: true, Item: integrations.MediaItem{
				IntegrationID: 1, ExternalID: "7-s1", ShowExternalID: "7", Type: integrations.MediaTypeSeason,
			}})
		}, saved, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			database, bus, svc := setupSunsetTest(t)
			seedHold(t, svc, "7", tt.days)
			if err := database.Model(&db.PreferenceSet{}).Where("id = 1").Update("sunset_rescore_enabled", tt.rescore).Error; err != nil {
				t.Fatal(err)
			}
			check := unchangedLibrary(t, svc)
			tt.change(&check)
			review, err := svc.Review(1, check, SunsetDeps{Settings: NewSettingsService(database, bus), Deletion: deletionForSunset(t, svc)})
			if err != nil {
				t.Fatal(err)
			}
			var hold db.SunsetQueueItem
			if err := database.First(&hold).Error; err != nil {
				t.Fatal(err)
			}
			if hold.Status != tt.want || review.Keep[hold.ID] != tt.keep {
				t.Errorf("status %q, keep %v; want %q, %v", hold.Status, review.Keep[hold.ID], tt.want, tt.keep)
			}
			if queued := tt.want == deleted; (review.Queued == 1) != queued || (review.Freed == 100) != queued {
				t.Errorf("review = %+v, want queued: %v", review, queued)
			}
			if wasSaved := tt.want == saved; (review.Saved == 1) != wasSaved {
				t.Errorf("review = %+v, want saved: %v", review, wasSaved)
			}
		})
	}
}

// The members of a collection are deleted together or not at all.
func TestReview_Collection(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(check *SunsetCheck)
		queued int
	}{
		"one low score":        {func(c *SunsetCheck) { c.Items[0].Score = 0.1 }, 2},
		"one protected":        {func(c *SunsetCheck) { c.Items[0].IsProtected = true }, 0},
		"one snoozed":          {func(c *SunsetCheck) { c.Snoozed = map[string]bool{db.ItemKey(1, "1"): true} }, 0},
		"one already gone":     {func(c *SunsetCheck) { c.Items = c.Items[1:] }, 1},
		"every score is lower": {func(c *SunsetCheck) { c.Items[0].Score, c.Items[1].Score = 0.1, 0.1 }, 0},
	} {
		t.Run(name, func(t *testing.T) {
			database, bus, svc := setupSunsetTest(t)
			seedHold(t, svc, "1", -1)
			seedHold(t, svc, "2", -1)
			if err := database.Model(&db.SunsetQueueItem{}).Where("1 = 1").Update("collection_group", "Serenity Collection").Error; err != nil {
				t.Fatal(err)
			}
			check := unchangedLibrary(t, svc)
			tt.change(&check)
			review, err := svc.Review(1, check, SunsetDeps{Settings: NewSettingsService(database, bus), Deletion: deletionForSunset(t, svc)})
			if err != nil || review.Queued != tt.queued {
				t.Errorf("queued %d (error %v), want %d", review.Queued, err, tt.queued)
			}
		})
	}
}

func TestReview_HigherScoreFirst(t *testing.T) {
	database, bus, svc := setupSunsetTest(t)
	seedHold(t, svc, "low", -5)
	seedHold(t, svc, "high", -1)
	database.Model(&db.SunsetQueueItem{}).Where("external_id = ?", "low").Update("score", 0.5)
	deps := SunsetDeps{Settings: NewSettingsService(database, bus), Deletion: deletionForSunset(t, svc)}
	reviewUnchanged(t, svc, 1, deps)
	if queued := deps.Deletion.ListQueuedItems(); len(queued) != 2 || queued[0].ExternalID != "high" {
		t.Errorf("queued %+v, want the higher score first", queued)
	}
}

func TestReview_FailedSaveIsNotPublished(t *testing.T) {
	database, _, svc := setupSunsetTest(t)
	seedHold(t, svc, "7", 30)
	check := unchangedLibrary(t, svc)
	check.Items[0].Score = 0.1
	settings := NewSettingsService(database, svc.bus)
	ch := svc.bus.Subscribe()
	defer svc.bus.Unsubscribe(ch)
	dbtest.Fail(t, database, dbtest.Update, "sunset_queue", 0)
	if review, err := svc.Review(1, check, SunsetDeps{Settings: settings}); err != nil || review.Saved != 0 {
		t.Fatalf("review = %+v (error %v), want nothing saved", review, err)
	}
	select {
	case e := <-ch:
		t.Errorf("published %s", e.EventType())
	case <-time.After(20 * time.Millisecond):
	}
}
