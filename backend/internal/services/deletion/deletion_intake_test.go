package deletion

import (
	"errors"
	"testing"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/engine"
	"capacitarr/internal/events"
	"capacitarr/internal/integrations"
	"capacitarr/internal/services/approval"
)

// mockApprovalUpserter implements ApprovalReturnerUpserter for intake tests.
type mockApprovalUpserter struct {
	items []db.ApprovalQueueItem
	err   error
}

func (m *mockApprovalUpserter) UpsertPending(item db.ApprovalQueueItem) (bool, error) {
	if m.err != nil {
		return false, m.err
	}
	m.items = append(m.items, item)
	return true, nil
}

// ---------------------------------------------------------------------------
// QueueFromEngine tests
// ---------------------------------------------------------------------------

func TestQueueFromEngine_ConvertsRequest(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: false, deletionQueueDelaySeconds: 1},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{},
		Clients:       &mockClientResolver{},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	err := svc.QueueFromEngine(EngineDeleteRequest{
		Client:             &mockIntegration{},
		Item:               integrations.MediaItem{Title: "Firefly", ExternalID: "Firefly", Type: "show", SizeBytes: 500},
		Score:              0.85,
		Factors:            []engine.ScoreFactor{{Name: "size", RawScore: 0.5}},
		RunStatsID:         42,
		DiskGroupID:        7,
		CollectionGroup:    "SciFi Collection",
		AddImportExclusion: true,
	})
	if err != nil {
		t.Fatalf("QueueFromEngine returned error: %v", err)
	}

	// Verify it landed in the queue with correct fields
	if svc.QueueLen() != 1 {
		t.Fatalf("expected queue length 1, got %d", svc.QueueLen())
	}

	// Verify the event was published
	deadline := drainQueuedEvent(t, ch)
	if deadline == nil {
		t.Fatal("expected DeletionQueuedEvent, got timeout")
	}
	if deadline.MediaName != "Firefly" {
		t.Errorf("expected media name 'Firefly', got %q", deadline.MediaName)
	}
}

func TestQueueFromEngine_SetsTriggerAndMode(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: false, deletionQueueDelaySeconds: 300},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{},
		Clients:       &mockClientResolver{},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	_ = svc.QueueFromEngine(EngineDeleteRequest{
		Client:      &mockIntegration{},
		Item:        integrations.MediaItem{Title: "Serenity", ExternalID: "Serenity", Type: "movie", SizeBytes: 100},
		DiskGroupID: 3,
	})

	// Peek at the internal queue to verify trigger and mode
	svc.queuedMu.Lock()
	if len(svc.queuedItems) != 1 {
		svc.queuedMu.Unlock()
		t.Fatal("expected 1 queued item")
	}
	job := svc.queuedItems[0]
	svc.queuedMu.Unlock()

	if job.Trigger != db.TriggerEngine {
		t.Errorf("expected trigger %q, got %q", db.TriggerEngine, job.Trigger)
	}
	if job.EnqueuedMode != db.ModeAuto {
		t.Errorf("expected enqueued mode %q, got %q", db.ModeAuto, job.EnqueuedMode)
	}
	if job.DiskGroupID == nil || *job.DiskGroupID != 3 {
		t.Error("expected DiskGroupID to be pointer to 3")
	}
}

func TestQueueFromEngine_RespectsEnqueuedMode(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: false, deletionQueueDelaySeconds: 300},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{},
		Clients:       &mockClientResolver{},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	_ = svc.QueueFromEngine(EngineDeleteRequest{
		Client:       &mockIntegration{},
		Item:         integrations.MediaItem{Title: "Serenity", ExternalID: "Serenity", Type: "movie", SizeBytes: 100},
		DiskGroupID:  3,
		EnqueuedMode: db.ModeSunset,
	})

	svc.queuedMu.Lock()
	if len(svc.queuedItems) != 1 {
		svc.queuedMu.Unlock()
		t.Fatal("expected 1 queued item")
	}
	job := svc.queuedItems[0]
	svc.queuedMu.Unlock()

	if job.EnqueuedMode != db.ModeSunset {
		t.Errorf("expected enqueued mode %q, got %q", db.ModeSunset, job.EnqueuedMode)
	}
	if job.ForceDryRun {
		t.Error("expected live job (ForceDryRun false)")
	}
}

// ---------------------------------------------------------------------------
// QueueFromApproval tests
// ---------------------------------------------------------------------------

func TestQueueFromApproval_FullResolution(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)

	dgID := uint(5)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeAuto, deletionQueueDelaySeconds: 300},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{mode: db.ModeAuto},
		Clients:       &mockClientResolver{deleter: &mockIntegration{}, config: &db.IntegrationConfig{AddImportExclusion: true}},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	item := &db.ApprovalQueueItem{
		ID:              10,
		MediaName:       "Firefly",
		MediaType:       "show",
		ScoreDetails:    `[{"name":"size","score":0.5}]`,
		SizeBytes:       1024,
		Score:           0.75,
		IntegrationID:   1,
		ExternalID:      "ext-1",
		DiskGroupID:     &dgID,
		CollectionGroup: "SciFi",
	}

	err := svc.QueueFromApproval(item)
	if err != nil {
		t.Fatalf("QueueFromApproval returned error: %v", err)
	}

	// Verify the job was queued correctly
	svc.queuedMu.Lock()
	if len(svc.queuedItems) != 1 {
		svc.queuedMu.Unlock()
		t.Fatal("expected 1 queued item")
	}
	job := svc.queuedItems[0]
	svc.queuedMu.Unlock()

	if job.Trigger != db.TriggerApproval {
		t.Errorf("expected trigger %q, got %q", db.TriggerApproval, job.Trigger)
	}
	if job.ApprovalEntryID != 10 {
		t.Errorf("expected ApprovalEntryID 10, got %d", job.ApprovalEntryID)
	}
	if job.CollectionGroup != "SciFi" {
		t.Errorf("expected CollectionGroup 'SciFi', got %q", job.CollectionGroup)
	}
	if job.DiskGroupID == nil || *job.DiskGroupID != 5 {
		t.Error("expected DiskGroupID pointer to 5")
	}
	if job.AddImportExclusion != true {
		t.Error("expected AddImportExclusion true")
	}
	if job.ForceDryRun {
		t.Error("expected ForceDryRun false (deletions enabled, mode auto)")
	}
}

func TestQueueFromApproval_ClientResolutionFailure(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)

	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, deletionQueueDelaySeconds: 300},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{},
		Clients:       &mockClientResolver{err: errors.New("integration not found")},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	item := &db.ApprovalQueueItem{ID: 1, IntegrationID: 99}
	err := svc.QueueFromApproval(item)
	if err == nil {
		t.Fatal("expected error when client resolution fails")
	}
	if svc.QueueLen() != 0 {
		t.Error("expected empty queue after failed resolution")
	}
}

// ---------------------------------------------------------------------------
// QueueFromSunset tests
// ---------------------------------------------------------------------------

func TestQueueFromSunset_FullResolution(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)

	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, deletionQueueDelaySeconds: 300},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{},
		Clients:       &mockClientResolver{deleter: &mockIntegration{}, config: &db.IntegrationConfig{AddImportExclusion: false}},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	item := &db.SunsetQueueItem{
		ID:              20,
		MediaName:       "Serenity",
		MediaType:       "movie",
		ScoreDetails:    `[{"name":"age","score":0.9}]`,
		SizeBytes:       2048,
		Score:           0.9,
		IntegrationID:   2,
		ExternalID:      "ext-2",
		DiskGroupID:     8,
		CollectionGroup: "Action",
	}

	err := svc.QueueFromSunset(item, 0)
	if err != nil {
		t.Fatalf("QueueFromSunset returned error: %v", err)
	}

	svc.queuedMu.Lock()
	if len(svc.queuedItems) != 1 {
		svc.queuedMu.Unlock()
		t.Fatal("expected 1 queued item")
	}
	job := svc.queuedItems[0]
	svc.queuedMu.Unlock()

	if job.Trigger != db.TriggerEngine {
		t.Errorf("expected trigger %q, got %q", db.TriggerEngine, job.Trigger)
	}
	if job.EnqueuedMode != db.ModeSunset {
		t.Errorf("expected enqueued mode %q, got %q", db.ModeSunset, job.EnqueuedMode)
	}
	if job.SunsetQueueItemID != 20 {
		t.Errorf("expected SunsetQueueItemID 20, got %d", job.SunsetQueueItemID)
	}
	if job.DiskGroupID == nil || *job.DiskGroupID != 8 {
		t.Error("expected DiskGroupID pointer to 8")
	}
	if job.AddImportExclusion != false {
		t.Error("expected AddImportExclusion false (from integration config)")
	}
	if job.CollectionGroup != "Action" {
		t.Errorf("expected CollectionGroup 'Action', got %q", job.CollectionGroup)
	}
	if job.Item.IntegrationID != 2 {
		t.Errorf("expected MediaItem.IntegrationID 2, got %d", job.Item.IntegrationID)
	}
}

func TestQueueFromSunset_ClientResolutionFailure(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)

	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, deletionQueueDelaySeconds: 300},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{},
		Clients:       &mockClientResolver{err: errors.New("integration gone")},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	item := &db.SunsetQueueItem{ID: 30, IntegrationID: 99}
	err := svc.QueueFromSunset(item, 0)
	if err == nil {
		t.Fatal("expected error when client resolution fails")
	}
}

// ---------------------------------------------------------------------------
// QueueManual tests
// ---------------------------------------------------------------------------

func TestQueueManual_QueuesInAutoMode(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)

	dgID := uint(3)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeAuto, deletionQueueDelaySeconds: 300},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{mode: db.ModeAuto, diskGroupID: &dgID},
		Clients:       &mockClientResolver{deleter: &mockIntegration{}},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	upserter := &mockApprovalUpserter{}
	result, err := svc.QueueManual([]approval.ManualDeleteRequest{
		{MediaName: "Firefly", MediaType: "show", IntegrationID: 1, ExternalID: "Firefly", SizeBytes: 500, Score: 0.8, ScoreDetails: `[]`},
		{MediaName: "Serenity", MediaType: "movie", IntegrationID: 1, ExternalID: "Serenity", SizeBytes: 1000, Score: 0.9, ScoreDetails: `[]`},
	}, upserter)
	if err != nil {
		t.Fatalf("QueueManual returned error: %v", err)
	}

	if result.Queued != 2 {
		t.Errorf("expected 2 queued, got %d", result.Queued)
	}
	if result.Total != 2 {
		t.Errorf("expected 2 total, got %d", result.Total)
	}
	if svc.QueueLen() != 2 {
		t.Errorf("expected queue length 2, got %d", svc.QueueLen())
	}
	if len(upserter.items) != 0 {
		t.Errorf("expected 0 approval upserts, got %d", len(upserter.items))
	}
}

func TestQueueManual_RoutesToApprovalQueue(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)

	dgID := uint(5)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeApproval, deletionQueueDelaySeconds: 300},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{mode: db.ModeApproval, diskGroupID: &dgID},
		Clients:       &mockClientResolver{deleter: &mockIntegration{}},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	upserter := &mockApprovalUpserter{}
	result, err := svc.QueueManual([]approval.ManualDeleteRequest{
		{MediaName: "Firefly", MediaType: "show", IntegrationID: 1, ExternalID: "Firefly", SizeBytes: 500, Score: 0.8},
	}, upserter)
	if err != nil {
		t.Fatalf("QueueManual returned error: %v", err)
	}

	// Item should have been routed to approval, not deletion queue
	if svc.QueueLen() != 0 {
		t.Errorf("expected empty deletion queue, got %d items", svc.QueueLen())
	}
	if len(upserter.items) != 1 {
		t.Fatalf("expected 1 approval upsert, got %d", len(upserter.items))
	}
	if upserter.items[0].MediaName != "Firefly" {
		t.Errorf("expected approval item 'Firefly', got %q", upserter.items[0].MediaName)
	}
	if !upserter.items[0].UserInitiated {
		t.Error("expected UserInitiated=true on approval item")
	}
	if result.Queued != 1 {
		t.Errorf("expected Queued=1 (approval counts as queued), got %d", result.Queued)
	}
}

func TestQueueManual_ReportsApprovalSaveFailure(t *testing.T) {
	svc := newTestDeletionService(newTestBus(t), NewAuditLogService(setupTestDB(t)))
	dgID := uint(5)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeApproval, deletionQueueDelaySeconds: 300},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{mode: db.ModeApproval, diskGroupID: &dgID},
		Clients:       &mockClientResolver{deleter: &mockIntegration{}},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	result, err := svc.QueueManual([]approval.ManualDeleteRequest{
		{MediaName: "Serenity", MediaType: "movie", IntegrationID: 1, ExternalID: "Serenity"},
	}, &mockApprovalUpserter{err: errors.New("constraint failed")})
	if err != nil {
		t.Fatalf("QueueManual returned error: %v", err)
	}
	if result.Queued != 0 || result.Failed != 1 {
		t.Errorf("got queued=%d failed=%d, want queued=0 failed=1", result.Queued, result.Failed)
	}
}

func TestQueueManual_ClientFailureSkipsItem(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)

	dgID := uint(3)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeAuto, deletionQueueDelaySeconds: 300},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{mode: db.ModeAuto, diskGroupID: &dgID},
		Clients:       &mockClientResolver{err: errors.New("integration gone")},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	upserter := &mockApprovalUpserter{}
	result, err := svc.QueueManual([]approval.ManualDeleteRequest{
		{MediaName: "Firefly", MediaType: "show", IntegrationID: 99, ExternalID: "Firefly"},
	}, upserter)
	if err != nil {
		t.Fatalf("QueueManual returned error: %v", err)
	}

	if result.Queued != 0 {
		t.Errorf("expected 0 queued (client failed), got %d", result.Queued)
	}
	if result.Failed != 1 {
		t.Errorf("expected 1 failed (client failed), got %d", result.Failed)
	}
	if svc.QueueLen() != 0 {
		t.Error("expected empty queue after client failure")
	}
}

func TestQueueManual_MissingIdentityFails(t *testing.T) {
	svc := newTestDeletionService(newTestBus(t), NewAuditLogService(setupTestDB(t)))
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeAuto},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{},
		Clients:       &mockClientResolver{deleter: &mockIntegration{}},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	result, err := svc.QueueManual([]approval.ManualDeleteRequest{
		{MediaName: "Serenity", MediaType: "movie", IntegrationID: 1},
		{MediaName: "Serenity", MediaType: "movie", ExternalID: "1"},
		{MediaName: "Serenity", MediaType: "movie", IntegrationID: 1, ExternalID: "1"},
	}, &mockApprovalUpserter{})
	if err != nil {
		t.Fatalf("QueueManual returned error: %v", err)
	}
	if result.Failed != 2 || result.Queued != 1 {
		t.Errorf("failed=%d queued=%d, want 2 and 1", result.Failed, result.Queued)
	}
}

func TestQueueManual_ReportsQueueFullSkipped(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := newTestDeletionService(bus, NewAuditLogService(database))

	dgID := uint(3)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeAuto, deletionQueueDelaySeconds: 300},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{mode: db.ModeAuto, diskGroupID: &dgID},
		Clients:       &mockClientResolver{deleter: &mockIntegration{}},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})
	fillDeletionQueue(svc, 500)

	result, err := svc.QueueManual([]approval.ManualDeleteRequest{
		{MediaName: "Firefly", MediaType: "show", IntegrationID: 1, ExternalID: "Firefly", SizeBytes: 500, Score: 0.8},
		{MediaName: "Serenity", MediaType: "movie", IntegrationID: 1, ExternalID: "Serenity", SizeBytes: 1000, Score: 0.9},
	}, &mockApprovalUpserter{})
	if err != nil {
		t.Fatalf("QueueManual returned error: %v", err)
	}
	if result.Queued != 0 {
		t.Errorf("queued = %d, want 0", result.Queued)
	}
	if result.QueueFullSkipped != 2 {
		t.Errorf("QueueFullSkipped = %d, want 2", result.QueueFullSkipped)
	}
	if result.Total != 2 {
		t.Errorf("Total = %d, want 2", result.Total)
	}
}

// failingGroupResolver cannot tell which disk group an item belongs to.
type failingGroupResolver struct{ mockDiskGroupModeReader }

func (*failingGroupResolver) ResolveForItem(uint, string) (*db.DiskGroup, error) {
	return nil, errors.New("no disk group matches")
}

func TestQueueManual_UnresolvedDiskGroupFailsClosed(t *testing.T) {
	svc := newTestDeletionService(newTestBus(t), NewAuditLogService(setupTestDB(t)))
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeAuto},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &failingGroupResolver{},
		Clients:       &mockClientResolver{deleter: &mockIntegration{}},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	result, err := svc.QueueManual([]approval.ManualDeleteRequest{
		{MediaName: "Serenity", MediaType: "movie", IntegrationID: 1, ExternalID: "1"},
	}, &mockApprovalUpserter{})
	if err != nil {
		t.Fatalf("QueueManual returned error: %v", err)
	}
	if result.Failed != 1 || result.Queued != 0 || svc.QueueLen() != 0 {
		t.Errorf("failed=%d queued=%d queue=%d, want 1, 0, 0", result.Failed, result.Queued, svc.QueueLen())
	}
}

type mockSunsetHoldCreator struct {
	items   []db.SunsetQueueItem
	held    map[string]bool
	failErr error
}

func (m *mockSunsetHoldCreator) QueueUserHold(item db.SunsetQueueItem) (bool, error) {
	if m.failErr != nil {
		return false, m.failErr
	}
	key := db.ItemKey(item.IntegrationID, item.ExternalID)
	if m.held[key] {
		return false, nil
	}
	if m.held == nil {
		m.held = map[string]bool{}
	}
	m.held[key] = true
	m.items = append(m.items, item)
	return true, nil
}

func TestQueueManual_RoutesToSunsetHold(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)

	dgID := uint(7)
	holds := &mockSunsetHoldCreator{}
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeSunset, deletionQueueDelaySeconds: 300},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{mode: db.ModeSunset, diskGroupID: &dgID},
		Clients:       &mockClientResolver{deleter: &mockIntegration{}},
		SunsetCleaner: &mockSunsetQueueCleaner{},
		SunsetHolds:   holds,
	})

	result, err := svc.QueueManual([]approval.ManualDeleteRequest{
		{MediaName: "Firefly", MediaType: "show", IntegrationID: 1, ExternalID: "ext-1", SizeBytes: 500, Score: 0.8},
	}, &mockApprovalUpserter{})
	if err != nil {
		t.Fatalf("QueueManual returned error: %v", err)
	}
	if svc.QueueLen() != 0 {
		t.Errorf("expected empty deletion queue, got %d", svc.QueueLen())
	}
	if len(holds.items) != 1 {
		t.Fatalf("expected 1 sunset hold, got %d", len(holds.items))
	}
	if holds.items[0].Trigger != db.TriggerUser {
		t.Errorf("trigger = %q, want user", holds.items[0].Trigger)
	}
	if holds.items[0].DiskGroupID != dgID {
		t.Errorf("disk group = %d, want %d", holds.items[0].DiskGroupID, dgID)
	}
	if result.Queued != 1 {
		t.Errorf("Queued = %d, want 1", result.Queued)
	}
	if result.Mode != db.ModeSunset {
		t.Errorf("Mode = %q, want sunset", result.Mode)
	}
}

func TestQueueManual_SunsetAlreadyHeldIsNoop(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := newTestDeletionService(bus, NewAuditLogService(database))

	dgID := uint(7)
	holds := &mockSunsetHoldCreator{held: map[string]bool{db.ItemKey(1, "ext-1"): true}}
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeSunset},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{mode: db.ModeSunset, diskGroupID: &dgID},
		Clients:       &mockClientResolver{deleter: &mockIntegration{}},
		SunsetCleaner: &mockSunsetQueueCleaner{},
		SunsetHolds:   holds,
	})

	result, err := svc.QueueManual([]approval.ManualDeleteRequest{
		{MediaName: "Firefly", MediaType: "show", IntegrationID: 1, ExternalID: "ext-1"},
	}, &mockApprovalUpserter{})
	if err != nil {
		t.Fatalf("QueueManual returned error: %v", err)
	}
	if len(holds.items) != 0 {
		t.Errorf("expected no new holds, got %d", len(holds.items))
	}
	if result.Queued != 1 {
		t.Errorf("already-held still counts as queued, got %d", result.Queued)
	}
	if svc.QueueLen() != 0 {
		t.Error("must not enqueue a live delete for an existing sunset hold")
	}
}

// ---------------------------------------------------------------------------
// Helper: drainQueuedEvent
// ---------------------------------------------------------------------------

func drainQueuedEvent(t *testing.T, ch chan events.Event) *events.DeletionQueuedEvent {
	t.Helper()
	deadline := testEventTimeout
	timer := make(chan struct{})
	go func() {
		<-time.After(deadline)
		close(timer)
	}()
	for {
		select {
		case evt := <-ch:
			if qe, ok := evt.(events.DeletionQueuedEvent); ok {
				return &qe
			}
		case <-timer:
			return nil
		}
	}
}
