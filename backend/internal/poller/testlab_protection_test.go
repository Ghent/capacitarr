package poller

import (
	"testing"
	"time"

	"golang.org/x/time/rate"

	"capacitarr/internal/db"
	"capacitarr/internal/db/dbtest"
	"capacitarr/internal/services"
	"capacitarr/internal/services/approval"
	"capacitarr/internal/testlab"
)

// These tests cover items that a rule protects while they wait in the deletion queue (#181).

// queueWithDelay queues deletions the way each mode does it, and leaves time to change
// the rules before the first one starts.
func queueWithDelay(t *testing.T, source string) (*services.Registry, *testlab.Lab) {
	t.Helper()
	mode := map[string]string{"engine": db.ModeAuto, "sunset": db.ModeSunset, "approval": db.ModeApproval, "manual": db.ModeAuto}[source]
	p, reg, lab := setupLab(t, "shared-disk", mode)
	reg.Deletion.SetTestPace(rate.NewLimiter(rate.Inf, 1), time.Second)
	switch source {
	case "engine":
		p.poll()
	case "sunset":
		setUpSunset(t, p, reg)
		p.poll() // Above the critical threshold, so holds are released right away
	case "approval":
		p.poll()
		items, err := reg.Approval.ListQueue(db.StatusPending, 100, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			if _, err := reg.Approval.ExecuteApproval(item.ID, services.ExecuteApprovalDeps{Deletion: reg.Deletion}); err != nil {
				t.Fatal(err)
			}
		}
	case "manual":
		if _, err := reg.Deletion.QueueManual([]approval.ManualDeleteRequest{{
			MediaName: "Serenity Rising", MediaType: "movie", IntegrationID: integrationNamed(t, reg, "radarr").ID, ExternalID: "4",
		}}, reg.Approval); err != nil {
			t.Fatal(err)
		}
	}
	if reg.Deletion.QueueLen() == 0 {
		t.Fatal("nothing was queued, so this test proves nothing")
	}
	return reg, lab
}

// protectEverything adds a rule for each app. It uses a field that a queued item does not
// have itself, unless it came straight from the engine.
func protectEverything(t *testing.T, reg *services.Registry) {
	t.Helper()
	for _, app := range []string{"radarr", "sonarr"} {
		id := integrationNamed(t, reg, app).ID
		if _, err := reg.Rules.Create(db.CustomRule{
			IntegrationID: &id, Field: "quality", Operator: "==", Value: "HD-1080p", Effect: "always_keep", Enabled: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	reg.Preview.InvalidatePreviewCache("rule_created") // Usually done by a listener
}

func TestLab_ItemsProtectedWhileQueuedAreKept(t *testing.T) {
	for _, source := range []string{"engine", "sunset", "approval", "manual"} {
		t.Run(source, func(t *testing.T) {
			reg, lab := queueWithDelay(t, source)
			protectEverything(t, reg)
			waitForEmptyQueue(t, reg)
			if changes := lab.Requests(testlab.Changes); len(changes) != 0 {
				t.Errorf("deleted protected items: %+v", changes)
			}
			var entries []db.AuditLogEntry
			if err := reg.DB.Where("action = ?", db.ActionCancelled).Find(&entries).Error; err != nil {
				t.Fatal(err)
			}
			if len(entries) == 0 {
				t.Error("the audit log does not show the skipped items")
			}
			var stuck int64
			if err := reg.DB.Model(&db.SunsetQueueItem{}).Where("expired_at IS NOT NULL").Count(&stuck).Error; err != nil || stuck != 0 {
				t.Errorf("%d sunset holds are still claimed, %v", stuck, err)
			}
			if err := reg.DB.Model(&db.ApprovalQueueItem{}).Where("status = ?", db.StatusApproved).Count(&stuck).Error; err != nil || stuck != 0 {
				t.Errorf("%d approvals were not returned, %v", stuck, err)
			}
		})
	}
}

func TestLab_NothingIsDeletedIfTheRulesCannotBeLoaded(t *testing.T) {
	for _, source := range []string{"engine", "sunset", "approval", "manual"} {
		t.Run(source, func(t *testing.T) {
			reg, lab := queueWithDelay(t, source)
			dbtest.Fail(t, reg.DB, dbtest.Read, "custom_rules", 0)
			waitForEmptyQueue(t, reg)
			if changes := lab.Requests(testlab.Changes); len(changes) != 0 {
				t.Errorf("deleted without knowing the rules: %+v", changes)
			}
		})
	}
}
