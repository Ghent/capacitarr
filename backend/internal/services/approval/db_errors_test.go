package approval

import (
	"errors"
	"testing"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/db/dbtest"
	"capacitarr/internal/events"
)

func TestTransitions_FailedReloadChangesNothing(t *testing.T) {
	tests := []struct {
		name string
		from string
		run  func(*ApprovalService, uint) error
	}{
		{"approve", db.StatusPending, func(s *ApprovalService, id uint) error { _, err := s.Approve(id); return err }},
		{"reject", db.StatusPending, func(s *ApprovalService, id uint) error { _, err := s.Reject(id, 24); return err }},
		{"reject group", db.StatusPending, func(s *ApprovalService, _ uint) error { _, err := s.RejectGroup("Firefly", 24); return err }},
		{"unsnooze", db.StatusRejected, func(s *ApprovalService, id uint) error { _, err := s.Unsnooze(id); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			database := setupTestDB(t)
			bus := newTestBus(t)
			integration := db.IntegrationConfig{Type: "sonarr", Name: "Sonarr", URL: "http://localhost:8989", APIKey: "k"}
			if err := database.Create(&integration).Error; err != nil {
				t.Fatalf("Failed to seed integration: %v", err)
			}
			item := db.ApprovalQueueItem{
				MediaName: "Firefly", MediaType: "show", IntegrationID: integration.ID, ExternalID: "1",
				CollectionGroup: "Firefly", Status: tt.from,
			}
			if err := database.Create(&item).Error; err != nil {
				t.Fatalf("Failed to seed entry: %v", err)
			}
			published := bus.Subscribe()

			restore := dbtest.Fail(t, database, dbtest.Read, "approval_queue", 1)
			err := tt.run(NewApprovalService(database, bus), item.ID)
			restore()

			if !errors.Is(err, dbtest.ErrInjected) || errors.Is(err, ErrApprovalNotFound) {
				t.Errorf("error = %v, want the database error", err)
			}
			var stored db.ApprovalQueueItem
			if err := database.First(&stored, item.ID).Error; err != nil {
				t.Fatalf("Failed to load entry: %v", err)
			}
			if stored.Status != tt.from {
				t.Errorf("status = %q despite the error, want %q", stored.Status, tt.from)
			}
			assertNoEvent(t, published)
		})
	}
}

func assertNoEvent(t *testing.T, published <-chan events.Event) {
	t.Helper()
	select {
	case event := <-published:
		t.Errorf("published %q although nothing changed", event.EventType())
	case <-time.After(20 * time.Millisecond):
	}
}

func TestUpserts_FailedLookupDoesNotCreateDuplicate(t *testing.T) {
	database := setupTestDB(t)
	svc := NewApprovalService(database, newTestBus(t))
	dbtest.Fail(t, database, dbtest.Read, "approval_queue", 0)
	// Any insert would fail with a different error.
	dbtest.Fail(t, database, dbtest.Create, "approval_queue", 0)

	if _, err := svc.UpsertPending(db.ApprovalQueueItem{MediaName: "Serenity", IntegrationID: 1, ExternalID: "7"}); err == nil || err.Error() != "failed to look up pending entry: "+dbtest.ErrInjected.Error() {
		t.Errorf("UpsertPending error = %v, want the failed lookup", err)
	}
	if _, err := svc.CreateSnoozedEntry("Serenity", "movie", 1, "7", nil, 24); err == nil || err.Error() != "failed to look up entry to snooze: "+dbtest.ErrInjected.Error() {
		t.Errorf("CreateSnoozedEntry error = %v, want the failed lookup", err)
	}
}
