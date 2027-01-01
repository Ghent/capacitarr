package approval

import (
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/events"

	_ "github.com/ncruces/go-sqlite3/embed"
	"github.com/ncruces/go-sqlite3/gormlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// setupTestDB creates an in-memory SQLite database with migrations applied.
// Local helper to avoid importing testutil (which pulls in routes → services
// circular dependency).
func setupTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	database, err := gorm.Open(gormlite.Open(":memory:"), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		t.Fatalf("Failed to open in-memory SQLite: %v", err)
	}

	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("Failed to get underlying sql.DB: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)

	if err := db.RunMigrations(sqlDB); err != nil {
		t.Fatalf("Failed to run migrations: %v", err)
	}

	// Seed default preferences
	pref := db.PreferenceSet{ID: 1, DefaultDiskGroupMode: db.ModeDryRun, LogLevel: db.LogLevelInfo, AuditLogRetentionDays: 30}
	if err := database.FirstOrCreate(&pref, db.PreferenceSet{ID: 1}).Error; err != nil {
		t.Fatalf("Failed to seed preferences: %v", err)
	}

	return database
}

// newTestBus creates a new EventBus and registers a cleanup to close it.
func newTestBus(t *testing.T) *events.EventBus {
	t.Helper()
	bus := events.NewEventBus()
	t.Cleanup(func() { bus.Close() })
	return bus
}

// seedIntegration creates a minimal integration config for FK references.
func seedIntegration(t *testing.T, database *gorm.DB) uint {
	t.Helper()
	ic := db.IntegrationConfig{
		Type:   "sonarr",
		Name:   "Test Sonarr",
		URL:    "http://localhost:8989",
		APIKey: "test-key",
	}
	if err := database.Create(&ic).Error; err != nil {
		t.Fatalf("Failed to seed integration: %v", err)
	}
	return ic.ID
}

// seedPendingItem creates a pending approval queue item.
func seedPendingItem(t *testing.T, database *gorm.DB, integrationID uint) db.ApprovalQueueItem {
	t.Helper()
	item := db.ApprovalQueueItem{
		MediaName:     "Firefly",
		MediaType:     "show",
		SizeBytes:     5069636198,
		Score:         0.85,
		IntegrationID: integrationID,
		ExternalID:    "1",
		Status:        db.StatusPending,
	}
	if err := database.Create(&item).Error; err != nil {
		t.Fatalf("Failed to seed approval queue item: %v", err)
	}
	return item
}

func TestApprovalService_Approve(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	item := seedPendingItem(t, database, intID)

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	result, err := svc.Approve(item.ID)
	if err != nil {
		t.Fatalf("Approve returned error: %v", err)
	}

	if result.Status != db.StatusApproved {
		t.Errorf("expected status %q, got %q", db.StatusApproved, result.Status)
	}
	if result.Score != 0.85 {
		t.Errorf("expected score 0.85 preserved after approve, got %f", result.Score)
	}

	// Verify event was published
	select {
	case evt := <-ch:
		if evt.EventType() != "approval_approved" {
			t.Errorf("expected event type 'approval_approved', got %q", evt.EventType())
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for event")
	}
}

func TestApprovalService_Approve_NotPending(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	item := seedPendingItem(t, database, intID)

	// Approve once
	if _, err := svc.Approve(item.ID); err != nil {
		t.Fatalf("First approve failed: %v", err)
	}

	// Approve again should fail
	_, err := svc.Approve(item.ID)
	if err == nil {
		t.Fatal("expected error when approving non-pending item")
	}
}

func TestApprovalService_Approve_NotFound(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	_, err := svc.Approve(99999)
	if err == nil {
		t.Fatal("expected error for non-existent entry")
	}
}

func TestApprovalService_Reject(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	item := seedPendingItem(t, database, intID)

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	result, err := svc.Reject(item.ID, 24)
	if err != nil {
		t.Fatalf("Reject returned error: %v", err)
	}

	if result.Status != db.StatusRejected {
		t.Errorf("expected status %q, got %q", db.StatusRejected, result.Status)
	}
	if result.SnoozedUntil == nil {
		t.Fatal("expected SnoozedUntil to be set")
	}

	// Should be approximately 24 hours from now
	expected := time.Now().UTC().Add(24 * time.Hour)
	diff := result.SnoozedUntil.Sub(expected)
	if diff < -5*time.Second || diff > 5*time.Second {
		t.Errorf("SnoozedUntil is not ~24h from now: %v (diff: %v)", result.SnoozedUntil, diff)
	}

	// Verify event was published
	select {
	case evt := <-ch:
		if evt.EventType() != "approval_rejected" {
			t.Errorf("expected event type 'approval_rejected', got %q", evt.EventType())
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for event")
	}
}

func TestApprovalService_Reject_NotPending(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	item := seedPendingItem(t, database, intID)

	// Reject once
	if _, err := svc.Reject(item.ID, 24); err != nil {
		t.Fatalf("First reject failed: %v", err)
	}

	// Reject again should fail (status is now rejected)
	_, err := svc.Reject(item.ID, 24)
	if err == nil {
		t.Fatal("expected error when rejecting non-pending item")
	}
}

func TestApprovalService_Unsnooze(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	item := seedPendingItem(t, database, intID)

	// Reject first (reject → sets snoozed_until)
	if _, err := svc.Reject(item.ID, 24); err != nil {
		t.Fatalf("Reject failed: %v", err)
	}

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	result, err := svc.Unsnooze(item.ID)
	if err != nil {
		t.Fatalf("Unsnooze returned error: %v", err)
	}

	if result.Status != db.StatusPending {
		t.Errorf("expected status %q, got %q", db.StatusPending, result.Status)
	}
	if result.SnoozedUntil != nil {
		t.Error("expected SnoozedUntil to be cleared")
	}

	// Verify event was published
	select {
	case evt := <-ch:
		if evt.EventType() != "approval_unsnoozed" {
			t.Errorf("expected event type 'approval_unsnoozed', got %q", evt.EventType())
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for event")
	}
}

func TestApprovalService_Unsnooze_NotRejected(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	item := seedPendingItem(t, database, intID)

	// Try to unsnooze a pending item (should fail)
	_, err := svc.Unsnooze(item.ID)
	if err == nil {
		t.Fatal("expected error when unsnoozing non-rejected item")
	}
}

func TestApprovalService_Dismiss_Pending(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	item := seedPendingItem(t, database, intID)

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	err := svc.Dismiss(item.ID)
	if err != nil {
		t.Fatalf("Dismiss returned error: %v", err)
	}

	// Verify item was deleted from DB
	var count int64
	database.Model(&db.ApprovalQueueItem{}).Where("id = ?", item.ID).Count(&count)
	if count != 0 {
		t.Error("expected item to be deleted from DB")
	}

	// Verify event was published
	select {
	case evt := <-ch:
		if evt.EventType() != "approval_dismissed" {
			t.Errorf("expected event type 'approval_dismissed', got %q", evt.EventType())
		}
		dismissed, ok := evt.(events.ApprovalDismissedEvent)
		if !ok {
			t.Fatalf("expected ApprovalDismissedEvent, got %T", evt)
		}
		if dismissed.EntryID != item.ID {
			t.Errorf("expected entry ID %d, got %d", item.ID, dismissed.EntryID)
		}
		if dismissed.MediaName != "Firefly" {
			t.Errorf("expected media name 'Firefly', got %q", dismissed.MediaName)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for dismissed event")
	}
}

func TestApprovalService_Dismiss_Rejected(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	item := seedPendingItem(t, database, intID)

	// Reject the item first so it's in rejected status
	if _, err := svc.Reject(item.ID, 24); err != nil {
		t.Fatalf("Reject failed: %v", err)
	}

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	err := svc.Dismiss(item.ID)
	if err != nil {
		t.Fatalf("Dismiss returned error: %v", err)
	}

	// Verify item was deleted from DB
	var count int64
	database.Model(&db.ApprovalQueueItem{}).Where("id = ?", item.ID).Count(&count)
	if count != 0 {
		t.Error("expected rejected item to be deleted from DB")
	}

	// Verify event was published
	select {
	case evt := <-ch:
		if evt.EventType() != "approval_dismissed" {
			t.Errorf("expected event type 'approval_dismissed', got %q", evt.EventType())
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for dismissed event")
	}
}

func TestApprovalService_Dismiss_Approved(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	item := seedPendingItem(t, database, intID)

	// Approve the item
	if _, err := svc.Approve(item.ID); err != nil {
		t.Fatalf("Approve failed: %v", err)
	}

	// Dismissing an approved item should fail
	err := svc.Dismiss(item.ID)
	if err == nil {
		t.Fatal("expected error when dismissing approved item")
	}

	// Verify item still exists in DB
	var count int64
	database.Model(&db.ApprovalQueueItem{}).Where("id = ?", item.ID).Count(&count)
	if count != 1 {
		t.Error("expected approved item to still exist in DB")
	}
}

func TestApprovalService_Dismiss_NotFound(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	err := svc.Dismiss(99999)
	if err == nil {
		t.Fatal("expected error for non-existent entry")
	}
}

func TestApprovalService_UpsertPending_Create(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)

	created, err := svc.UpsertPending(db.ApprovalQueueItem{
		MediaName:     "Serenity",
		MediaType:     "movie",
		SizeBytes:     1000000,
		Score:         0.90,
		IntegrationID: intID,
		ExternalID:    "42",
	})
	if err != nil {
		t.Fatalf("UpsertPending returned error: %v", err)
	}
	if !created {
		t.Error("expected created=true for new item")
	}

	// Verify in DB
	var count int64
	database.Model(&db.ApprovalQueueItem{}).Count(&count)
	if count != 1 {
		t.Errorf("expected 1 item in queue, got %d", count)
	}

	// Verify score is stored
	var item db.ApprovalQueueItem
	database.First(&item)
	if item.Score != 0.90 {
		t.Errorf("expected score 0.90, got %f", item.Score)
	}
}

func TestApprovalService_UpsertPending_Update(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)

	// Create first
	_, err := svc.UpsertPending(db.ApprovalQueueItem{
		MediaName:     "Serenity",
		MediaType:     "movie",
		SizeBytes:     1000000,
		Score:         0.80,
		IntegrationID: intID,
		ExternalID:    "42",
	})
	if err != nil {
		t.Fatalf("First UpsertPending failed: %v", err)
	}

	// Upsert again with updated reason and score
	created, err := svc.UpsertPending(db.ApprovalQueueItem{
		MediaName:     "Serenity",
		MediaType:     "movie",
		SizeBytes:     2000000,
		Score:         0.95,
		IntegrationID: intID,
		ExternalID:    "42",
	})
	if err != nil {
		t.Fatalf("Second UpsertPending failed: %v", err)
	}
	if created {
		t.Error("expected created=false for upsert of existing item")
	}

	// Verify only 1 item in queue
	var count int64
	database.Model(&db.ApprovalQueueItem{}).Count(&count)
	if count != 1 {
		t.Errorf("expected 1 item in queue after upsert, got %d", count)
	}

	// Verify updated values
	var item db.ApprovalQueueItem
	database.First(&item)
	if item.Score != 0.95 {
		t.Errorf("expected updated score, got %f", item.Score)
	}
	if item.SizeBytes != 2000000 {
		t.Errorf("expected updated size, got %d", item.SizeBytes)
	}
}

func TestApprovalService_BulkUnsnooze(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)

	// Create 3 items, reject 2 of them
	for i, name := range []string{"Serenity", "Serenity 2", "Serenity 3"} {
		item := db.ApprovalQueueItem{
			MediaName: name, MediaType: "movie",
			SizeBytes: 1000, IntegrationID: intID, ExternalID: string(rune('1' + i)),
			Status: db.StatusPending,
		}
		if err := database.Create(&item).Error; err != nil {
			t.Fatalf("Failed to create item: %v", err)
		}
	}

	// Reject first two
	var items []db.ApprovalQueueItem
	database.Find(&items)
	for i := 0; i < 2; i++ {
		if _, err := svc.Reject(items[i].ID, 24); err != nil {
			t.Fatalf("Reject failed: %v", err)
		}
	}

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	count, err := svc.BulkUnsnooze(nil)
	if err != nil {
		t.Fatalf("BulkUnsnooze returned error: %v", err)
	}
	if count != 2 {
		t.Errorf("expected 2 unsnoozed, got %d", count)
	}

	// All items should be pending now
	var rejected int64
	database.Model(&db.ApprovalQueueItem{}).Where("status = ?", db.StatusRejected).Count(&rejected)
	if rejected != 0 {
		t.Errorf("expected 0 rejected items after bulk unsnooze, got %d", rejected)
	}

	// Verify event published
	select {
	case evt := <-ch:
		if evt.EventType() != "approval_bulk_unsnoozed" {
			t.Errorf("expected event type 'approval_bulk_unsnoozed', got %q", evt.EventType())
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for bulk unsnooze event")
	}
}

func TestApprovalService_BulkUnsnooze_NoSnoozed(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	count, err := svc.BulkUnsnooze(nil)
	if err != nil {
		t.Fatalf("BulkUnsnooze returned error: %v", err)
	}
	if count != 0 {
		t.Errorf("expected 0 unsnoozed when no items, got %d", count)
	}
}

func TestApprovalService_CleanExpiredSnoozes(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)

	// Create items with expired and active snoozes
	expired := time.Now().UTC().Add(-1 * time.Hour) // Expired
	active := time.Now().UTC().Add(24 * time.Hour)  // Still active

	for _, tc := range []struct {
		name string
		snz  *time.Time
	}{
		{"Serenity (Expired)", &expired},
		{"Serenity (Active)", &active},
	} {
		item := db.ApprovalQueueItem{
			MediaName: tc.name, MediaType: "movie",
			SizeBytes: 1000, IntegrationID: intID, ExternalID: "x",
			Status: db.StatusRejected, SnoozedUntil: tc.snz,
		}
		if err := database.Create(&item).Error; err != nil {
			t.Fatalf("Failed to create item: %v", err)
		}
	}

	count, err := svc.CleanExpiredSnoozes()
	if err != nil {
		t.Fatalf("CleanExpiredSnoozes returned error: %v", err)
	}
	if count != 1 {
		t.Errorf("expected 1 expired snooze cleaned, got %d", count)
	}

	// Verify: expired item is now pending, active item is still rejected
	var expiredItem db.ApprovalQueueItem
	database.Where("media_name = ?", "Serenity (Expired)").First(&expiredItem)
	if expiredItem.Status != db.StatusPending {
		t.Errorf("expected expired item to be pending, got %q", expiredItem.Status)
	}

	var activeItem db.ApprovalQueueItem
	database.Where("media_name = ?", "Serenity (Active)").First(&activeItem)
	if activeItem.Status != db.StatusRejected {
		t.Errorf("expected active item to still be rejected, got %q", activeItem.Status)
	}
}

func TestApprovalService_RecoverOrphans(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)

	// Create an approved item (orphaned — no deletion in progress)
	item := db.ApprovalQueueItem{
		MediaName: "Serenity", MediaType: "movie",
		SizeBytes: 1000, IntegrationID: intID, ExternalID: "orphan",
		Status: db.StatusApproved,
	}
	if err := database.Create(&item).Error; err != nil {
		t.Fatalf("Failed to create item: %v", err)
	}

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	count, err := svc.RecoverOrphans()
	if err != nil {
		t.Fatalf("RecoverOrphans returned error: %v", err)
	}
	if count != 1 {
		t.Errorf("expected 1 orphan recovered, got %d", count)
	}

	// Verify item is now pending
	var recovered db.ApprovalQueueItem
	database.First(&recovered, item.ID)
	if recovered.Status != db.StatusPending {
		t.Errorf("expected recovered item to be pending, got %q", recovered.Status)
	}

	// Verify event published
	select {
	case evt := <-ch:
		if evt.EventType() != "approval_orphans_recovered" {
			t.Errorf("expected event type 'approval_orphans_recovered', got %q", evt.EventType())
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for orphan recovery event")
	}
}

func TestApprovalService_ListQueue(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)

	// Create items with different statuses
	_, _ = svc.UpsertPending(db.ApprovalQueueItem{
		MediaName: "Firefly", MediaType: "show",
		IntegrationID: intID, ExternalID: "1",
	})
	_, _ = svc.UpsertPending(db.ApprovalQueueItem{
		MediaName: "Serenity", MediaType: "movie",
		IntegrationID: intID, ExternalID: "2",
	})

	// All items
	items, err := svc.ListQueue("", 100, nil)
	if err != nil {
		t.Fatalf("ListQueue returned error: %v", err)
	}
	if len(items) != 2 {
		t.Errorf("expected 2 items, got %d", len(items))
	}

	// Filter by status
	pendingItems, err := svc.ListQueue("pending", 100, nil)
	if err != nil {
		t.Fatalf("ListQueue(pending) returned error: %v", err)
	}
	if len(pendingItems) != 2 {
		t.Errorf("expected 2 pending items, got %d", len(pendingItems))
	}
}

func TestApprovalService_ListQueue_Limit(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)

	for i := 0; i < 5; i++ {
		_, _ = svc.UpsertPending(db.ApprovalQueueItem{
			MediaName: "Firefly " + string(rune('A'+i)), MediaType: "show",
			IntegrationID: intID, ExternalID: string(rune('1' + i)),
		})
	}

	items, err := svc.ListQueue("", 3, nil)
	if err != nil {
		t.Fatalf("ListQueue returned error: %v", err)
	}
	if len(items) != 3 {
		t.Errorf("expected 3 items (limit), got %d", len(items))
	}
}

func TestApprovalService_ClearQueue(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)

	// Create 4 items: 1 pending, 1 snoozed, 1 with an expired snooze, 1 approved
	pending := db.ApprovalQueueItem{
		MediaName: "Firefly", MediaType: "show",
		SizeBytes: 5000, IntegrationID: intID, ExternalID: "1",
		Status: db.StatusPending,
	}
	if err := database.Create(&pending).Error; err != nil {
		t.Fatalf("Failed to create pending item: %v", err)
	}

	snoozedUntil := time.Now().UTC().Add(24 * time.Hour)
	snoozed := db.ApprovalQueueItem{
		MediaName: "Serenity", MediaType: "movie",
		SizeBytes: 3000, IntegrationID: intID, ExternalID: "2",
		Status: db.StatusRejected, SnoozedUntil: &snoozedUntil,
	}
	if err := database.Create(&snoozed).Error; err != nil {
		t.Fatalf("Failed to create snoozed item: %v", err)
	}

	expiredAt := time.Now().UTC().Add(-time.Hour)
	expired := db.ApprovalQueueItem{
		MediaName: "Serenity", MediaType: "movie",
		SizeBytes: 3000, IntegrationID: intID, ExternalID: "4",
		Status: db.StatusRejected, SnoozedUntil: &expiredAt,
	}
	if err := database.Create(&expired).Error; err != nil {
		t.Fatalf("Failed to create expired item: %v", err)
	}

	approved := db.ApprovalQueueItem{
		MediaName: "Firefly - Season 1", MediaType: "season",
		SizeBytes: 8000, IntegrationID: intID, ExternalID: "3",
		Status: db.StatusApproved,
	}
	if err := database.Create(&approved).Error; err != nil {
		t.Fatalf("Failed to create approved item: %v", err)
	}

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	count, err := svc.ClearQueue()
	if err != nil {
		t.Fatalf("ClearQueue returned error: %v", err)
	}
	if count != 2 {
		t.Errorf("expected 2 items cleared, got %d", count)
	}

	// The active snooze and the approved item remain
	var remaining []string
	database.Model(&db.ApprovalQueueItem{}).Order("external_id").Pluck("external_id", &remaining)
	if !slices.Equal(remaining, []string{"2", "3"}) {
		t.Errorf("remaining external IDs = %v, want the snoozed 2 and the approved 3", remaining)
	}

	// Verify event published
	select {
	case evt := <-ch:
		if evt.EventType() != "approval_queue_cleared" {
			t.Errorf("expected event type 'approval_queue_cleared', got %q", evt.EventType())
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for queue cleared event")
	}
}

func TestApprovalService_ClearQueue_PreservesApproved(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)

	// Create only an approved item
	approved := db.ApprovalQueueItem{
		MediaName: "Firefly", MediaType: "show",
		SizeBytes: 5000, IntegrationID: intID, ExternalID: "1",
		Status: db.StatusApproved,
	}
	if err := database.Create(&approved).Error; err != nil {
		t.Fatalf("Failed to create approved item: %v", err)
	}

	count, err := svc.ClearQueue()
	if err != nil {
		t.Fatalf("ClearQueue returned error: %v", err)
	}
	if count != 0 {
		t.Errorf("expected 0 items cleared (only approved present), got %d", count)
	}

	// Verify approved item still exists
	var remaining int64
	database.Model(&db.ApprovalQueueItem{}).Count(&remaining)
	if remaining != 1 {
		t.Errorf("expected 1 item remaining, got %d", remaining)
	}
}

// Clear All is the user's own request, so unlike automatic clearing it also
// removes active snoozes.
func TestApprovalService_ClearAll_RemovesSnoozes(t *testing.T) {
	database := setupTestDB(t)
	svc := NewApprovalService(database, newTestBus(t))
	intID := seedIntegration(t, database)
	snoozedUntil := time.Now().UTC().Add(24 * time.Hour)
	for _, item := range []db.ApprovalQueueItem{
		{ExternalID: "pending", Status: db.StatusPending},
		{ExternalID: "snoozed", Status: db.StatusRejected, SnoozedUntil: &snoozedUntil},
		{ExternalID: "approved", Status: db.StatusApproved},
		{ExternalID: "user", Status: db.StatusPending, UserInitiated: true},
	} {
		item.MediaName, item.MediaType, item.IntegrationID = "Serenity", "movie", intID
		if err := database.Create(&item).Error; err != nil {
			t.Fatalf("create item: %v", err)
		}
	}

	if cleared, err := svc.ClearAll(); err != nil || cleared != 2 {
		t.Fatalf("ClearAll = %d, %v, want 2 cleared", cleared, err)
	}
	var remaining []string
	database.Model(&db.ApprovalQueueItem{}).Order("external_id").Pluck("external_id", &remaining)
	if !slices.Equal(remaining, []string{"approved", "user"}) {
		t.Errorf("remaining = %v, want approved and user", remaining)
	}
}

func TestApprovalService_ClearQueue_Empty(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	count, err := svc.ClearQueue()
	if err != nil {
		t.Fatalf("ClearQueue returned error: %v", err)
	}
	if count != 0 {
		t.Errorf("expected 0 items cleared on empty queue, got %d", count)
	}

	// No event should be published for empty queue
	select {
	case evt := <-ch:
		t.Errorf("unexpected event published: %q", evt.EventType())
	case <-time.After(100 * time.Millisecond):
		// Expected: no event
	}
}

func TestApprovalService_ClearQueue_PublishesEvent(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)

	// Create multiple pending items
	for i, name := range []string{"Firefly", "Serenity"} {
		item := db.ApprovalQueueItem{
			MediaName: name, MediaType: "show",
			SizeBytes: 1000, IntegrationID: intID, ExternalID: string(rune('1' + i)),
			Status: db.StatusPending,
		}
		if err := database.Create(&item).Error; err != nil {
			t.Fatalf("Failed to create item: %v", err)
		}
	}

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	count, err := svc.ClearQueue()
	if err != nil {
		t.Fatalf("ClearQueue returned error: %v", err)
	}
	if count != 2 {
		t.Errorf("expected 2 items cleared, got %d", count)
	}

	// Verify event with correct count
	select {
	case evt := <-ch:
		cleared, ok := evt.(events.ApprovalQueueClearedEvent)
		if !ok {
			t.Fatalf("expected ApprovalQueueClearedEvent, got %T", evt)
		}
		if cleared.Count != 2 {
			t.Errorf("expected event count 2, got %d", cleared.Count)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for queue cleared event")
	}
}

func TestApprovalService_ClearQueueForDiskGroup(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)

	// Create two disk groups
	dg1 := db.DiskGroup{MountPath: "/mnt/media1", TotalBytes: 1e9, UsedBytes: 9e8, ThresholdPct: 80, TargetPct: 70}
	dg2 := db.DiskGroup{MountPath: "/mnt/media2", TotalBytes: 1e9, UsedBytes: 9e8, ThresholdPct: 80, TargetPct: 70}
	if err := database.Create(&dg1).Error; err != nil {
		t.Fatalf("Failed to create disk group 1: %v", err)
	}
	if err := database.Create(&dg2).Error; err != nil {
		t.Fatalf("Failed to create disk group 2: %v", err)
	}

	// Seed items: 2 pending in group 1, 1 pending in group 2, 1 approved and 1 snoozed in group 1
	snoozedUntil := time.Now().UTC().Add(24 * time.Hour)
	dg1ID := dg1.ID
	dg2ID := dg2.ID
	items := []db.ApprovalQueueItem{
		{MediaName: "Firefly", MediaType: "show", SizeBytes: 5000, IntegrationID: intID, ExternalID: "1", Status: db.StatusPending, DiskGroupID: &dg1ID},
		{MediaName: "Serenity", MediaType: "movie", SizeBytes: 3000, IntegrationID: intID, ExternalID: "2", Status: db.StatusPending, DiskGroupID: &dg1ID},
		{MediaName: "Firefly - Season 1", MediaType: "season", SizeBytes: 8000, IntegrationID: intID, ExternalID: "3", Status: db.StatusPending, DiskGroupID: &dg2ID},
		{MediaName: "Firefly - Season 2", MediaType: "season", SizeBytes: 4000, IntegrationID: intID, ExternalID: "4", Status: db.StatusApproved, DiskGroupID: &dg1ID},
		{MediaName: "Serenity", MediaType: "movie", SizeBytes: 4000, IntegrationID: intID, ExternalID: "5", Status: db.StatusRejected, SnoozedUntil: &snoozedUntil, DiskGroupID: &dg1ID},
	}
	for i := range items {
		if err := database.Create(&items[i]).Error; err != nil {
			t.Fatalf("Failed to create item %d: %v", i, err)
		}
	}

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	// Clear only group 1
	count, err := svc.ClearQueueForDiskGroup(dg1ID)
	if err != nil {
		t.Fatalf("ClearQueueForDiskGroup returned error: %v", err)
	}
	if count != 2 {
		t.Errorf("expected 2 items cleared from group 1, got %d", count)
	}

	// Verify the group 2 item and group 1's approved and snoozed items remain
	var remaining []db.ApprovalQueueItem
	database.Order("external_id ASC").Find(&remaining)
	if len(remaining) != 3 {
		t.Fatalf("expected 3 remaining items, got %d", len(remaining))
	}
	if remaining[2].ExternalID != "5" || remaining[2].SnoozedUntil == nil {
		t.Errorf("expected the active snooze (ext ID 5) to be kept, got %+v", remaining[2])
	}
	// Group 2 pending item should be untouched
	if remaining[0].ExternalID != "3" || remaining[0].Status != db.StatusPending {
		t.Errorf("expected group 2 pending item (ext ID 3), got ext=%q status=%q", remaining[0].ExternalID, remaining[0].Status)
	}
	// Group 1 approved item should be preserved
	if remaining[1].ExternalID != "4" || remaining[1].Status != db.StatusApproved {
		t.Errorf("expected group 1 approved item (ext ID 4), got ext=%q status=%q", remaining[1].ExternalID, remaining[1].Status)
	}

	// Verify event published
	select {
	case evt := <-ch:
		cleared, ok := evt.(events.ApprovalQueueClearedEvent)
		if !ok {
			t.Fatalf("expected ApprovalQueueClearedEvent, got %T", evt)
		}
		if cleared.Count != 2 {
			t.Errorf("expected event count 2, got %d", cleared.Count)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for queue cleared event")
	}
}

func TestApprovalService_ClearQueueForDiskGroup_NoItems(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	// Clear a nonexistent disk group — should return 0, no error, no event
	count, err := svc.ClearQueueForDiskGroup(999)
	if err != nil {
		t.Fatalf("ClearQueueForDiskGroup returned error: %v", err)
	}
	if count != 0 {
		t.Errorf("expected 0 items cleared, got %d", count)
	}
}

// seedDiskGroup creates a minimal disk group for FK references.
func seedDiskGroup(t *testing.T, database *gorm.DB) uint {
	t.Helper()
	dg := db.DiskGroup{
		MountPath:    "/mnt/media",
		TotalBytes:   1000000000,
		UsedBytes:    900000000,
		ThresholdPct: 80.0,
		TargetPct:    70.0,
	}
	if err := database.Create(&dg).Error; err != nil {
		t.Fatalf("Failed to seed disk group: %v", err)
	}
	return dg.ID
}

func TestApprovalService_ListPendingForDiskGroup(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	dgID := seedDiskGroup(t, database)

	// Create a second disk group for cross-group filtering
	otherDG := db.DiskGroup{MountPath: "/mnt/other", TotalBytes: 500000000, UsedBytes: 400000000, ThresholdPct: 80.0, TargetPct: 70.0}
	if err := database.Create(&otherDG).Error; err != nil {
		t.Fatalf("Failed to create other disk group: %v", err)
	}
	otherDGID := otherDG.ID

	// Create pending items: two for our disk group, one for another
	for _, item := range []db.ApprovalQueueItem{
		{MediaName: "Firefly", MediaType: "show", Status: db.StatusPending, IntegrationID: intID, ExternalID: "1", DiskGroupID: &dgID},
		{MediaName: "Serenity", MediaType: "movie", Status: db.StatusPending, IntegrationID: intID, ExternalID: "2", DiskGroupID: &dgID},
		{MediaName: "Firefly - Season 2", MediaType: "show", Status: db.StatusPending, IntegrationID: intID, ExternalID: "3", DiskGroupID: &otherDGID},
		{MediaName: "Firefly - Season 1", MediaType: "show", Status: db.StatusRejected, IntegrationID: intID, ExternalID: "4", DiskGroupID: &dgID},
	} {
		if err := database.Create(&item).Error; err != nil {
			t.Fatalf("Failed to create item: %v", err)
		}
	}

	items, err := svc.ListPendingForDiskGroup(dgID)
	if err != nil {
		t.Fatalf("ListPendingForDiskGroup returned error: %v", err)
	}

	if len(items) != 2 {
		t.Errorf("expected 2 pending items for disk group, got %d", len(items))
	}

	// Verify the items are the correct ones
	names := make(map[string]bool)
	for _, item := range items {
		names[item.MediaName] = true
	}
	if !names["Firefly"] || !names["Serenity"] {
		t.Errorf("expected Firefly and Serenity, got %v", names)
	}
}

func TestApprovalService_ReconcileQueue_DismissesStaleItems(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	dgID := seedDiskGroup(t, database)

	// Create 3 pending items for the disk group
	for _, item := range []db.ApprovalQueueItem{
		{MediaName: "Firefly", MediaType: "show", Status: db.StatusPending, IntegrationID: intID, ExternalID: "1", DiskGroupID: &dgID},
		{MediaName: "Serenity", MediaType: "movie", Status: db.StatusPending, IntegrationID: intID, ExternalID: "2", DiskGroupID: &dgID},
		{MediaName: "Firefly - Season 1", MediaType: "season", Status: db.StatusPending, IntegrationID: intID, ExternalID: "3", DiskGroupID: &dgID},
	} {
		if err := database.Create(&item).Error; err != nil {
			t.Fatalf("Failed to create item: %v", err)
		}
	}

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	// Only Firefly's identity is still needed — the other two should be dismissed
	neededKeys := map[string]bool{
		db.ItemKey(intID, "1"): true,
	}

	dismissed, err := svc.ReconcileQueue(dgID, neededKeys)
	if err != nil {
		t.Fatalf("ReconcileQueue returned error: %v", err)
	}

	if dismissed != 2 {
		t.Errorf("expected 2 items dismissed, got %d", dismissed)
	}

	// Verify only the needed item remains
	var remaining []db.ApprovalQueueItem
	database.Where("disk_group_id = ?", dgID).Find(&remaining)
	if len(remaining) != 1 {
		t.Fatalf("expected 1 remaining item, got %d", len(remaining))
	}
	if remaining[0].MediaName != "Firefly" {
		t.Errorf("expected remaining item to be 'Firefly', got %q", remaining[0].MediaName)
	}

	// Verify reconciliation event was published
	select {
	case evt := <-ch:
		reconciled, ok := evt.(events.ApprovalQueueReconciledEvent)
		if !ok {
			t.Fatalf("expected ApprovalQueueReconciledEvent, got %T", evt)
		}
		if reconciled.Dismissed != 2 {
			t.Errorf("expected event dismissed count 2, got %d", reconciled.Dismissed)
		}
		if reconciled.DiskGroupID != dgID {
			t.Errorf("expected event disk group ID %d, got %d", dgID, reconciled.DiskGroupID)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for reconciliation event")
	}
}

func TestApprovalService_ReconcileQueue_LeavesRejectedUntouched(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	dgID := seedDiskGroup(t, database)

	snoozedUntil := time.Now().UTC().Add(24 * time.Hour)

	// Create a pending and a rejected item
	for _, item := range []db.ApprovalQueueItem{
		{MediaName: "Firefly", MediaType: "show", Status: db.StatusPending, IntegrationID: intID, ExternalID: "1", DiskGroupID: &dgID},
		{MediaName: "Serenity", MediaType: "movie", Status: db.StatusRejected, SnoozedUntil: &snoozedUntil, IntegrationID: intID, ExternalID: "2", DiskGroupID: &dgID},
	} {
		if err := database.Create(&item).Error; err != nil {
			t.Fatalf("Failed to create item: %v", err)
		}
	}

	// No items are still needed — pending should be dismissed, rejected should stay
	dismissed, err := svc.ReconcileQueue(dgID, map[string]bool{})
	if err != nil {
		t.Fatalf("ReconcileQueue returned error: %v", err)
	}

	if dismissed != 1 {
		t.Errorf("expected 1 item dismissed (pending only), got %d", dismissed)
	}

	// Verify rejected item is preserved
	var remaining []db.ApprovalQueueItem
	database.Where("disk_group_id = ?", dgID).Find(&remaining)
	if len(remaining) != 1 {
		t.Fatalf("expected 1 remaining item (rejected), got %d", len(remaining))
	}
	if remaining[0].Status != db.StatusRejected {
		t.Errorf("expected remaining item to be rejected, got %q", remaining[0].Status)
	}
}

func TestApprovalService_ReconcileQueue_NoopWhenAllNeeded(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	dgID := seedDiskGroup(t, database)

	// Create pending items
	for _, item := range []db.ApprovalQueueItem{
		{MediaName: "Firefly", MediaType: "show", Status: db.StatusPending, IntegrationID: intID, ExternalID: "1", DiskGroupID: &dgID},
		{MediaName: "Serenity", MediaType: "movie", Status: db.StatusPending, IntegrationID: intID, ExternalID: "2", DiskGroupID: &dgID},
	} {
		if err := database.Create(&item).Error; err != nil {
			t.Fatalf("Failed to create item: %v", err)
		}
	}

	// All items are still needed
	neededKeys := map[string]bool{
		db.ItemKey(intID, "1"): true,
		db.ItemKey(intID, "2"): true,
	}

	dismissed, err := svc.ReconcileQueue(dgID, neededKeys)
	if err != nil {
		t.Fatalf("ReconcileQueue returned error: %v", err)
	}

	if dismissed != 0 {
		t.Errorf("expected 0 items dismissed, got %d", dismissed)
	}

	// Verify all items remain
	var remaining []db.ApprovalQueueItem
	database.Where("disk_group_id = ?", dgID).Find(&remaining)
	if len(remaining) != 2 {
		t.Errorf("expected 2 remaining items, got %d", len(remaining))
	}
}

func TestApprovalService_ReconcileQueue_PreservesUserInitiated(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	dgID := seedDiskGroup(t, database)

	for _, item := range []db.ApprovalQueueItem{
		{MediaName: "Engine Pick", MediaType: "movie", Status: db.StatusPending, IntegrationID: intID, ExternalID: "eng-1", DiskGroupID: &dgID},
		{MediaName: "User Pick", MediaType: "movie", Status: db.StatusPending, IntegrationID: intID, ExternalID: "usr-1", DiskGroupID: &dgID, UserInitiated: true},
	} {
		if err := database.Create(&item).Error; err != nil {
			t.Fatalf("Failed to create item: %v", err)
		}
	}

	dismissed, err := svc.ReconcileQueue(dgID, map[string]bool{})
	if err != nil {
		t.Fatalf("ReconcileQueue returned error: %v", err)
	}
	if dismissed != 1 {
		t.Errorf("expected 1 dismissed (engine only), got %d", dismissed)
	}

	var remaining []db.ApprovalQueueItem
	database.Where("disk_group_id = ?", dgID).Find(&remaining)
	if len(remaining) != 1 {
		t.Fatalf("expected 1 remaining item, got %d", len(remaining))
	}
	if !remaining[0].UserInitiated || remaining[0].MediaName != "User Pick" {
		t.Errorf("expected user-initiated User Pick to remain, got %+v", remaining[0])
	}
}

func TestApprovalService_Exit_KeepsUserInitiatedAndSnooze(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	dgID := seedDiskGroup(t, database)
	otherGroup := db.DiskGroup{MountPath: "/mnt/other", TotalBytes: 1000, UsedBytes: 500, ThresholdPct: 80, TargetPct: 70}
	if err := database.Create(&otherGroup).Error; err != nil {
		t.Fatalf("Failed to seed other disk group: %v", err)
	}
	other := otherGroup.ID
	snoozedUntil := time.Now().UTC().Add(24 * time.Hour)

	for _, item := range []db.ApprovalQueueItem{
		{MediaName: "Engine Pending", MediaType: "movie", Status: db.StatusPending, IntegrationID: intID, ExternalID: "e1", DiskGroupID: &dgID},
		{MediaName: "Engine Approved", MediaType: "movie", Status: db.StatusApproved, IntegrationID: intID, ExternalID: "e2", DiskGroupID: &dgID},
		{MediaName: "User Pending", MediaType: "movie", Status: db.StatusPending, IntegrationID: intID, ExternalID: "u1", DiskGroupID: &dgID, UserInitiated: true},
		{MediaName: "Snoozed", MediaType: "movie", Status: db.StatusRejected, IntegrationID: intID, ExternalID: "s1", DiskGroupID: &dgID, SnoozedUntil: &snoozedUntil},
		{MediaName: "Other Group", MediaType: "movie", Status: db.StatusPending, IntegrationID: intID, ExternalID: "o1", DiskGroupID: &other},
	} {
		if err := database.Create(&item).Error; err != nil {
			t.Fatalf("Failed to create item: %v", err)
		}
	}

	dismissed, err := svc.Exit(dgID)
	if err != nil {
		t.Fatalf("Exit returned error: %v", err)
	}
	if dismissed != 2 {
		t.Errorf("expected 2 dismissed (engine pending + returned-approved), got %d", dismissed)
	}

	var remaining []db.ApprovalQueueItem
	database.Find(&remaining)
	names := map[string]bool{}
	for _, item := range remaining {
		names[item.MediaName] = true
	}
	if names["Engine Pending"] || names["Engine Approved"] {
		t.Errorf("engine-queued items should be dismissed, remaining=%v", names)
	}
	if !names["User Pending"] {
		t.Error("user-initiated pending should be kept")
	}
	if !names["Snoozed"] {
		t.Error("active snooze should be kept")
	}
	if !names["Other Group"] {
		t.Error("other disk group's holds should be kept")
	}
}

// ---------------------------------------------------------------------------
// ReturnToPending tests
// ---------------------------------------------------------------------------

func TestApprovalService_ReturnToPending(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	item := seedPendingItem(t, database, intID)

	// Approve the item first
	approved, err := svc.Approve(item.ID)
	if err != nil {
		t.Fatalf("Approve returned error: %v", err)
	}
	if approved.Status != db.StatusApproved {
		t.Fatalf("expected status %q, got %q", db.StatusApproved, approved.Status)
	}

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	// Return to pending
	err = svc.ReturnToPending(item.ID)
	if err != nil {
		t.Fatalf("ReturnToPending returned error: %v", err)
	}

	// Verify status is pending
	var reloaded db.ApprovalQueueItem
	database.First(&reloaded, item.ID)
	if reloaded.Status != db.StatusPending {
		t.Errorf("expected status %q after ReturnToPending, got %q", db.StatusPending, reloaded.Status)
	}

	// Verify event was published
	select {
	case evt := <-ch:
		if evt.EventType() != "approval_returned_to_pending" {
			t.Errorf("expected event type 'approval_returned_to_pending', got %q", evt.EventType())
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for event")
	}
}

// The user can snooze an item, or change the mode, while its deletion is still queued.
func TestApprovalService_ReturnToPending_LeavesOtherItemsAlone(t *testing.T) {
	database := setupTestDB(t)
	svc := NewApprovalService(database, newTestBus(t))
	item := seedPendingItem(t, database, seedIntegration(t, database))
	if _, err := svc.Reject(item.ID, 24); err != nil {
		t.Fatal(err)
	}

	for _, id := range []uint{item.ID, 99999} {
		if err := svc.ReturnToPending(id); err != nil {
			t.Errorf("ReturnToPending(%d): %v", id, err)
		}
	}

	var reloaded db.ApprovalQueueItem
	if err := database.First(&reloaded, item.ID).Error; err != nil {
		t.Fatal(err)
	}
	if reloaded.Status != db.StatusRejected || reloaded.SnoozedUntil == nil {
		t.Errorf("the snooze is gone: %+v", reloaded)
	}
}

// An approved item waits for its deletion. A run or a manual delete must not list it
// a second time.
func TestApprovalService_DoesNotAddApprovedItemsAgain(t *testing.T) {
	database := setupTestDB(t)
	svc := NewApprovalService(database, newTestBus(t))
	item := seedPendingItem(t, database, seedIntegration(t, database))
	if _, err := svc.Approve(item.ID); err != nil {
		t.Fatal(err)
	}

	again := db.ApprovalQueueItem{
		MediaName: item.MediaName, MediaType: item.MediaType, SizeBytes: item.SizeBytes,
		IntegrationID: item.IntegrationID, ExternalID: item.ExternalID, DiskGroupID: item.DiskGroupID,
		Score: item.Score + 1,
	}
	if created, updated, err := svc.BulkUpsertPending([]db.ApprovalQueueItem{again}); err != nil || created+updated != 0 {
		t.Errorf("BulkUpsertPending = %d created, %d updated (error %v), want none", created, updated, err)
	}
	if created, err := svc.UpsertPending(again); err != nil || created {
		t.Errorf("UpsertPending = %v (error %v), want false", created, err)
	}

	var rows []db.ApprovalQueueItem
	if err := database.Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != db.StatusApproved || rows[0].Score != item.Score {
		t.Errorf("queue = %+v, want only the approved item, unchanged", rows)
	}
}

// RemoveEntry tests

func TestApprovalService_RemoveEntry(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	dgID := seedDiskGroup(t, database)

	// Create and approve an item
	item := db.ApprovalQueueItem{
		MediaName: "Firefly", MediaType: "show", SizeBytes: 1000,
		IntegrationID: intID, ExternalID: "1", Status: db.StatusApproved,
		DiskGroupID: &dgID,
	}
	database.Create(&item)

	// Remove the entry
	err := svc.RemoveEntry(item.ID)
	if err != nil {
		t.Fatalf("RemoveEntry returned error: %v", err)
	}

	// Verify the entry is gone
	var count int64
	database.Model(&db.ApprovalQueueItem{}).Where("id = ?", item.ID).Count(&count)
	if count != 0 {
		t.Errorf("expected entry to be deleted, but found %d rows", count)
	}
}

func TestApprovalService_RemoveEntry_NotFound(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	// RemoveEntry on a non-existent ID should not error (DELETE with no match is OK in GORM)
	err := svc.RemoveEntry(99999)
	if err != nil {
		t.Fatalf("RemoveEntry returned unexpected error: %v", err)
	}
}

func TestApprovalService_ListSnoozedKeys(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	dgID := seedDiskGroup(t, database)

	// Create a second disk group for cross-group filtering
	otherDG := db.DiskGroup{MountPath: "/mnt/other", TotalBytes: 500000000, UsedBytes: 400000000, ThresholdPct: 80.0, TargetPct: 70.0}
	if err := database.Create(&otherDG).Error; err != nil {
		t.Fatalf("Failed to create other disk group: %v", err)
	}
	otherDGID := otherDG.ID

	t.Run("empty when no snoozed items", func(t *testing.T) {
		keys, err := svc.ListSnoozedKeys(dgID)
		if err != nil {
			t.Fatalf("ListSnoozedKeys returned error: %v", err)
		}
		if len(keys) != 0 {
			t.Errorf("expected empty map, got %d keys", len(keys))
		}
	})

	// Seed some items: 2 snoozed on dgID, 1 snoozed on otherDGID, 1 pending on dgID
	snoozedUntil := time.Now().UTC().Add(24 * time.Hour)
	expiredSnooze := time.Now().UTC().Add(-1 * time.Hour)

	items := []db.ApprovalQueueItem{
		{MediaName: "Firefly", MediaType: "show", SizeBytes: 1000, IntegrationID: intID, ExternalID: "1", Status: db.StatusRejected, SnoozedUntil: &snoozedUntil, DiskGroupID: &dgID},
		{MediaName: "Serenity", MediaType: "movie", SizeBytes: 2000, IntegrationID: intID, ExternalID: "2", Status: db.StatusRejected, SnoozedUntil: &snoozedUntil, DiskGroupID: &dgID},
		{MediaName: "Firefly - Season 2", MediaType: "show", SizeBytes: 3000, IntegrationID: intID, ExternalID: "3", Status: db.StatusRejected, SnoozedUntil: &snoozedUntil, DiskGroupID: &otherDGID},
		{MediaName: "Firefly - Season 1", MediaType: "show", SizeBytes: 4000, IntegrationID: intID, ExternalID: "4", Status: db.StatusPending, DiskGroupID: &dgID},
		{MediaName: "Serenity 2", MediaType: "movie", SizeBytes: 5000, IntegrationID: intID, ExternalID: "5", Status: db.StatusRejected, SnoozedUntil: &expiredSnooze, DiskGroupID: &dgID},
	}
	for i := range items {
		if err := database.Create(&items[i]).Error; err != nil {
			t.Fatalf("Failed to create test item: %v", err)
		}
	}

	t.Run("returns snoozed keys for target disk group", func(t *testing.T) {
		keys, err := svc.ListSnoozedKeys(dgID)
		if err != nil {
			t.Fatalf("ListSnoozedKeys returned error: %v", err)
		}
		if len(keys) != 2 {
			t.Fatalf("expected 2 snoozed keys, got %d: %v", len(keys), keys)
		}
		if !keys[db.ItemKey(intID, "1")] {
			t.Error("expected Firefly|show in snoozed keys")
		}
		if !keys[db.ItemKey(intID, "2")] {
			t.Error("expected Serenity|movie in snoozed keys")
		}
	})

	t.Run("does not include items from other disk groups", func(t *testing.T) {
		keys, err := svc.ListSnoozedKeys(dgID)
		if err != nil {
			t.Fatalf("ListSnoozedKeys returned error: %v", err)
		}
		if keys[db.ItemKey(intID, "3")] {
			t.Error("should not include items from other disk group")
		}
	})

	t.Run("does not include pending items", func(t *testing.T) {
		keys, err := svc.ListSnoozedKeys(dgID)
		if err != nil {
			t.Fatalf("ListSnoozedKeys returned error: %v", err)
		}
		if keys[db.ItemKey(intID, "4")] {
			t.Error("should not include pending items")
		}
	})

	t.Run("does not include expired snoozes", func(t *testing.T) {
		keys, err := svc.ListSnoozedKeys(dgID)
		if err != nil {
			t.Fatalf("ListSnoozedKeys returned error: %v", err)
		}
		if keys[db.ItemKey(intID, "5")] {
			t.Error("should not include items with expired snooze")
		}
	})

	t.Run("returns correct keys for other disk group", func(t *testing.T) {
		keys, err := svc.ListSnoozedKeys(otherDGID)
		if err != nil {
			t.Fatalf("ListSnoozedKeys returned error: %v", err)
		}
		if len(keys) != 1 {
			t.Fatalf("expected 1 snoozed key for other DG, got %d", len(keys))
		}
		if !keys[db.ItemKey(intID, "3")] {
			t.Error("expected Firefly - Season 2|show in snoozed keys for other DG")
		}
	})

	t.Run("includes global snoozes with NULL disk_group_id", func(t *testing.T) {
		globalUntil := time.Now().UTC().Add(24 * time.Hour)
		global := db.ApprovalQueueItem{
			MediaName: "Serenity Director's Cut", MediaType: "movie", SizeBytes: 6000,
			IntegrationID: intID, ExternalID: "6", Status: db.StatusRejected,
			SnoozedUntil: &globalUntil, DiskGroupID: nil,
		}
		if err := database.Create(&global).Error; err != nil {
			t.Fatalf("Failed to create global snooze: %v", err)
		}

		keys, err := svc.ListSnoozedKeys(dgID)
		if err != nil {
			t.Fatalf("ListSnoozedKeys returned error: %v", err)
		}
		if !keys[db.ItemKey(intID, "6")] {
			t.Error("expected globally snoozed item (NULL disk_group_id) to match any disk group")
		}
	})
}

func TestApprovalService_BulkUpsertPending(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewApprovalService(database, bus)

	intID := seedIntegration(t, database)
	dgID := seedDiskGroup(t, database)

	t.Run("empty slice is a no-op", func(t *testing.T) {
		created, updated, err := svc.BulkUpsertPending(nil)
		if err != nil {
			t.Fatalf("BulkUpsertPending returned error: %v", err)
		}
		if created != 0 || updated != 0 {
			t.Errorf("expected 0/0, got created=%d updated=%d", created, updated)
		}
	})

	t.Run("creates new items when none exist", func(t *testing.T) {
		items := []db.ApprovalQueueItem{
			{MediaName: "Firefly", MediaType: "show", SizeBytes: 5000, Score: 0.9, IntegrationID: intID, ExternalID: "1", DiskGroupID: &dgID, Trigger: db.TriggerEngine},
			{MediaName: "Serenity", MediaType: "movie", SizeBytes: 3000, Score: 0.7, IntegrationID: intID, ExternalID: "2", DiskGroupID: &dgID, Trigger: db.TriggerEngine},
		}
		created, updated, err := svc.BulkUpsertPending(items)
		if err != nil {
			t.Fatalf("BulkUpsertPending returned error: %v", err)
		}
		if created != 2 {
			t.Errorf("expected 2 created, got %d", created)
		}
		if updated != 0 {
			t.Errorf("expected 0 updated, got %d", updated)
		}

		// Verify items are in DB
		var count int64
		database.Model(&db.ApprovalQueueItem{}).Where("status = ?", db.StatusPending).Count(&count)
		if count != 2 {
			t.Errorf("expected 2 pending items in DB, got %d", count)
		}
	})

	t.Run("updates existing pending items on second call", func(t *testing.T) {
		items := []db.ApprovalQueueItem{
			{MediaName: "Firefly", MediaType: "show", SizeBytes: 6000, Score: 0.95, IntegrationID: intID, ExternalID: "1", DiskGroupID: &dgID, Trigger: db.TriggerEngine},
			{MediaName: "Serenity", MediaType: "movie", SizeBytes: 4000, Score: 0.8, IntegrationID: intID, ExternalID: "2", DiskGroupID: &dgID, Trigger: db.TriggerEngine},
		}
		created, updated, err := svc.BulkUpsertPending(items)
		if err != nil {
			t.Fatalf("BulkUpsertPending returned error: %v", err)
		}
		if created != 0 {
			t.Errorf("expected 0 created, got %d", created)
		}
		if updated != 2 {
			t.Errorf("expected 2 updated, got %d", updated)
		}

		// Verify updated values
		var entry db.ApprovalQueueItem
		database.Where("media_name = ? AND media_type = ?", "Firefly", "show").First(&entry)
		if entry.SizeBytes != 6000 {
			t.Errorf("expected SizeBytes=6000 after update, got %d", entry.SizeBytes)
		}
		if entry.Score != 0.95 {
			t.Errorf("expected Score=0.95 after update, got %f", entry.Score)
		}
	})

	t.Run("handles mixed creates and updates", func(t *testing.T) {
		items := []db.ApprovalQueueItem{
			{MediaName: "Firefly", MediaType: "show", SizeBytes: 7000, Score: 0.99, IntegrationID: intID, ExternalID: "1", DiskGroupID: &dgID, Trigger: db.TriggerEngine},    // exists → update
			{MediaName: "Serenity 2", MediaType: "movie", SizeBytes: 2000, Score: 0.5, IntegrationID: intID, ExternalID: "3", DiskGroupID: &dgID, Trigger: db.TriggerEngine}, // new → create
		}
		created, updated, err := svc.BulkUpsertPending(items)
		if err != nil {
			t.Fatalf("BulkUpsertPending returned error: %v", err)
		}
		if created != 1 {
			t.Errorf("expected 1 created, got %d", created)
		}
		if updated != 1 {
			t.Errorf("expected 1 updated, got %d", updated)
		}
	})

	t.Run("does not clobber rejected items", func(t *testing.T) {
		// Create a rejected item
		snoozedUntil := time.Now().UTC().Add(24 * time.Hour)
		rejected := db.ApprovalQueueItem{
			MediaName: "Firefly - Season 1", MediaType: "show", SizeBytes: 9000,
			IntegrationID: intID, ExternalID: "99", Status: db.StatusRejected,
			SnoozedUntil: &snoozedUntil, DiskGroupID: &dgID,
		}
		if err := database.Create(&rejected).Error; err != nil {
			t.Fatalf("Failed to create rejected item: %v", err)
		}

		// Try to upsert with same media_name/media_type — should create a new pending entry
		items := []db.ApprovalQueueItem{
			{MediaName: "Firefly - Season 1", MediaType: "show", SizeBytes: 8000, Score: 0.6, IntegrationID: intID, ExternalID: "99", DiskGroupID: &dgID, Trigger: db.TriggerEngine},
		}
		created, _, err := svc.BulkUpsertPending(items)
		if err != nil {
			t.Fatalf("BulkUpsertPending returned error: %v", err)
		}
		if created != 1 {
			t.Errorf("expected 1 created (new pending alongside rejected), got %d", created)
		}

		// Verify the rejected item is unchanged
		var rejectedEntry db.ApprovalQueueItem
		database.Where("media_name = ? AND status = ?", "Firefly - Season 1", db.StatusRejected).First(&rejectedEntry)
		if rejectedEntry.SizeBytes != 9000 {
			t.Errorf("rejected item should be unchanged, got SizeBytes=%d", rejectedEntry.SizeBytes)
		}
	})
}

// SQLite allows only 1,000 levels in an expression, and a run can select more items than
// that (#203).
func TestApprovalService_BulkUpsertPending_ManyItems(t *testing.T) {
	database := setupTestDB(t)
	svc := NewApprovalService(database, newTestBus(t))
	intID, dgID := seedIntegration(t, database), seedDiskGroup(t, database)
	const many = 2100
	items := func() []db.ApprovalQueueItem {
		items := make([]db.ApprovalQueueItem, many)
		for i := range items {
			items[i] = db.ApprovalQueueItem{
				MediaName: fmt.Sprintf("Serenity %d", i), MediaType: "movie", IntegrationID: intID,
				ExternalID: strconv.Itoa(i), DiskGroupID: &dgID, Trigger: db.TriggerEngine,
			}
		}
		return items
	}

	created, updated, err := svc.BulkUpsertPending(items())
	if err != nil || created != many || updated != 0 {
		t.Fatalf("first call: %d created, %d updated (error %v), want %d created", created, updated, err, many)
	}

	// Items anywhere in the list must be recognized, also the last one.
	approved := []string{"0", "1000", strconv.Itoa(many - 1)}
	if err := database.Model(&db.ApprovalQueueItem{}).Where("external_id IN ?", approved).Update("status", db.StatusApproved).Error; err != nil {
		t.Fatal(err)
	}
	created, updated, err = svc.BulkUpsertPending(items())
	if err != nil || created != 0 || updated != many-len(approved) {
		t.Errorf("second call: %d created, %d updated (error %v), want all but the %d approved items updated", created, updated, err, len(approved))
	}
}

// Two items can share a title and type (a 4K and an HD Radarr, or the same
// integration on two disk groups). Each one is its own hold.
func TestApprovalService_HoldIdentityIsNotTitle(t *testing.T) {
	database := setupTestDB(t)
	svc := NewApprovalService(database, newTestBus(t))
	int1, int2 := seedIntegration(t, database), seedIntegration(t, database)
	dg1 := seedDiskGroup(t, database)
	other := db.DiskGroup{MountPath: "/mnt/other", TotalBytes: 1000}
	if err := database.Create(&other).Error; err != nil {
		t.Fatalf("create disk group: %v", err)
	}

	hold := func(dg *uint, integrationID uint, externalID, title string) db.ApprovalQueueItem {
		return db.ApprovalQueueItem{MediaName: title, MediaType: "movie", DiskGroupID: dg, IntegrationID: integrationID, ExternalID: externalID}
	}
	holds := []db.ApprovalQueueItem{
		hold(&dg1, int1, "1", "Serenity"),
		hold(&dg1, int1, "2", "Serenity"),
		hold(&dg1, int2, "1", "Serenity"),
		hold(&other.ID, int1, "1", "Serenity"),
		hold(nil, int1, "1", "Serenity"),
	}
	created, updated, err := svc.BulkUpsertPending(slices.Clone(holds))
	if err != nil || created != 5 || updated != 0 {
		t.Fatalf("bulk upsert: created=%d updated=%d err=%v, want 5 created", created, updated, err)
	}
	for i, h := range holds {
		h.MediaName = "Serenity (2005)" // a renamed item is still the same hold
		isNew, err := svc.UpsertPending(h)
		if err != nil || isNew {
			t.Errorf("upsert %d: created=%v err=%v, want an update", i, isNew, err)
		}
	}
	var names []string
	database.Model(&db.ApprovalQueueItem{}).Distinct().Pluck("media_name", &names)
	if !slices.Equal(names, []string{"Serenity (2005)"}) {
		t.Errorf("display names = %v, want every hold renamed", names)
	}

	if _, err := svc.CreateSnoozedEntry("Serenity", "movie", int1, "1", &dg1, 24); err != nil {
		t.Fatalf("CreateSnoozedEntry: %v", err)
	}
	keys, err := svc.ListSnoozedKeys(dg1)
	if err != nil {
		t.Fatalf("ListSnoozedKeys: %v", err)
	}
	if len(keys) != 1 || !keys[db.ItemKey(int1, "1")] {
		t.Errorf("snoozed keys = %v, want only integration %d item 1", keys, int1)
	}
	if keys, _ := svc.ListSnoozedKeys(other.ID); len(keys) != 0 {
		t.Errorf("snooze leaked into another disk group: %v", keys)
	}
}
