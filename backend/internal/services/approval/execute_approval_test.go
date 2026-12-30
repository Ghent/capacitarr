package approval

import (
	"errors"
	"slices"
	"testing"

	"gorm.io/gorm"

	"capacitarr/internal/db"
	"capacitarr/internal/db/dbtest"
	"capacitarr/internal/events"
)

var errQueue = errors.New("deletion queue refused the item")

// fakeQueue records the entries that were queued for deletion.
type fakeQueue struct {
	queued   []uint
	err      error
	onQueue  func(id uint) // runs before the entry is queued
	statuses []string      // the status each entry was queued with
}

func (q *fakeQueue) QueueFromApproval(item *db.ApprovalQueueItem) error {
	if q.onQueue != nil {
		q.onQueue(item.ID)
	}
	if q.err != nil {
		return q.err
	}
	q.queued = append(q.queued, item.ID)
	q.statuses = append(q.statuses, item.Status)
	return nil
}

// approvePaths are the two ways to approve: a single item and its group.
var approvePaths = map[string]func(*ApprovalService, uint, *fakeQueue) error{
	"single": func(s *ApprovalService, id uint, q *fakeQueue) error {
		_, err := s.ExecuteApproval(id, ExecuteApprovalDeps{Deletion: q})
		return err
	},
	"group": func(s *ApprovalService, _ uint, q *fakeQueue) error {
		_, err := s.ExecuteGroupApproval("Serenity Collection", ExecuteApprovalDeps{Deletion: q})
		return err
	},
}

func seedGroupItem(t *testing.T, database *gorm.DB) uint {
	t.Helper()
	item := db.ApprovalQueueItem{
		MediaName: "Serenity", MediaType: "movie", IntegrationID: seedIntegration(t, database), ExternalID: "1",
		CollectionGroup: "Serenity Collection", Status: db.StatusPending,
	}
	if err := database.Create(&item).Error; err != nil {
		t.Fatalf("Failed to seed entry: %v", err)
	}
	return item.ID
}

func assertStatus(t *testing.T, database *gorm.DB, id uint, want string) {
	t.Helper()
	entry, err := loadEntry(database, id)
	if err != nil {
		t.Fatalf("Failed to load entry: %v", err)
	}
	if entry.Status != want {
		t.Errorf("status = %q, want %q", entry.Status, want)
	}
}

func TestExecuteApproval_QueuesOnlyAfterSaving(t *testing.T) {
	for name, approve := range approvePaths {
		t.Run(name, func(t *testing.T) {
			database := setupTestDB(t)
			id := seedGroupItem(t, database)
			queue := &fakeQueue{}
			if err := approve(NewApprovalService(database, newTestBus(t)), id, queue); err != nil {
				t.Fatalf("approve: %v", err)
			}
			if !slices.Equal(queue.queued, []uint{id}) || !slices.Equal(queue.statuses, []string{db.StatusApproved}) {
				t.Errorf("queued %v with statuses %v, want the entry once, approved", queue.queued, queue.statuses)
			}
			assertStatus(t, database, id, db.StatusApproved)
		})
	}
}

func TestExecuteApproval_FailedSaveQueuesNothing(t *testing.T) {
	for name, approve := range approvePaths {
		t.Run(name, func(t *testing.T) {
			database := setupTestDB(t)
			id := seedGroupItem(t, database)
			bus := newTestBus(t)
			published := bus.Subscribe()
			queue := &fakeQueue{}

			restore := dbtest.Fail(t, database, dbtest.Update, "approval_queue", 0)
			err := approve(NewApprovalService(database, bus), id, queue)
			restore()

			if !errors.Is(err, dbtest.ErrInjected) {
				t.Errorf("error = %v, want the database error", err)
			}
			if len(queue.queued) != 0 {
				t.Error("the item was queued for deletion although its approval was not saved")
			}
			assertStatus(t, database, id, db.StatusPending)
			assertNoEvent(t, published)
		})
	}
}

// A rejection that arrives while the item is being approved must not leave a
// rejected item in the deletion queue.
func TestExecuteApproval_RejectedMeanwhile(t *testing.T) {
	for name, approve := range approvePaths {
		t.Run(name, func(t *testing.T) {
			database := setupTestDB(t)
			id := seedGroupItem(t, database)
			svc := NewApprovalService(database, newTestBus(t))
			var rejectErr error
			queue := &fakeQueue{onQueue: func(id uint) { _, rejectErr = svc.Reject(id, 24) }}

			if err := approve(svc, id, queue); err != nil {
				t.Fatalf("approve: %v", err)
			}
			if !errors.Is(rejectErr, ErrApprovalNotPending) {
				t.Errorf("reject error = %v, want ErrApprovalNotPending", rejectErr)
			}
			assertStatus(t, database, id, db.StatusApproved)
		})
	}
}

func TestExecuteApproval_FailedQueueReturnsToPending(t *testing.T) {
	for name, approve := range approvePaths {
		t.Run(name, func(t *testing.T) {
			database := setupTestDB(t)
			id := seedGroupItem(t, database)
			bus := newTestBus(t)
			published := bus.Subscribe()

			err := approve(NewApprovalService(database, bus), id, &fakeQueue{err: errQueue})
			if !errors.Is(err, errQueue) {
				t.Errorf("error = %v, want the queue error", err)
			}
			assertStatus(t, database, id, db.StatusPending)
			assertNoEvent(t, published)
		})
	}
}

// If the item cannot be set back to pending, it stays approved without being
// deleted, and the next start makes it pending again.
func TestExecuteApproval_FailedReturnIsRecoveredAtStartup(t *testing.T) {
	database := setupTestDB(t)
	id := seedGroupItem(t, database)
	svc := NewApprovalService(database, newTestBus(t))

	restore := dbtest.Fail(t, database, dbtest.Update, "approval_queue", 1)
	_, err := svc.ExecuteApproval(id, ExecuteApprovalDeps{Deletion: &fakeQueue{err: errQueue}})
	restore()
	if !errors.Is(err, errQueue) || !errors.Is(err, dbtest.ErrInjected) {
		t.Errorf("error = %v, want both the queue error and the database error", err)
	}
	assertStatus(t, database, id, db.StatusApproved)

	if count, err := svc.RecoverOrphans(); err != nil || count != 1 {
		t.Fatalf("RecoverOrphans = %d, %v; want 1 entry", count, err)
	}
	assertStatus(t, database, id, db.StatusPending)
}

// The worker can finish, and remove the entry, before ExecuteApproval returns.
func TestExecuteApproval_EntryRemovedByWorker(t *testing.T) {
	database := setupTestDB(t)
	id := seedGroupItem(t, database)
	bus := newTestBus(t)
	published := bus.Subscribe()
	svc := NewApprovalService(database, bus)
	queue := &fakeQueue{onQueue: func(id uint) {
		if err := svc.RemoveEntry(id); err != nil {
			t.Errorf("RemoveEntry: %v", err)
		}
	}}

	approved, err := svc.ExecuteApproval(id, ExecuteApprovalDeps{Deletion: queue})
	if err != nil || approved == nil || approved.Status != db.StatusApproved {
		t.Fatalf("ExecuteApproval = %+v, %v; want the approved entry", approved, err)
	}
	if event, ok := (<-published).(events.ApprovalApprovedEvent); !ok || event.EntryID != id {
		t.Errorf("event = %+v, want the approval", event)
	}
}
