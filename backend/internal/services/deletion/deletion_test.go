package deletion

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"capacitarr/internal/db"
	"capacitarr/internal/events"
	"capacitarr/internal/integrations"
	"capacitarr/internal/services/approval"
)

// errMockDelete is a sentinel error for simulating deletion failures in tests.
var errMockDelete = errors.New("mock delete error")

// mockSettingsReader implements SettingsReader for deletion tests.
type mockSettingsReader struct {
	deletionsEnabled          bool
	deletionQueueDelaySeconds int
	executionMode             string
	snoozeDurationHours       int
}

func (m *mockSettingsReader) GetPreferences() (db.PreferenceSet, error) {
	delay := m.deletionQueueDelaySeconds
	if delay == 0 {
		delay = 30 // default
	}
	mode := m.executionMode
	if mode == "" {
		mode = db.ModeDryRun // default
	}
	snooze := m.snoozeDurationHours
	if snooze == 0 {
		snooze = 24 // default
	}
	return db.PreferenceSet{
		DeletionsEnabled:          m.deletionsEnabled,
		DeletionQueueDelaySeconds: delay,
		DefaultDiskGroupMode:      mode,
		SnoozeDurationHours:       snooze,
		SunsetDays:                30,
	}, nil
}

func (m *mockSettingsReader) GetWeightMap() (map[string]int, error) {
	return map[string]int{}, nil
}

// mockEngineStatsWriter implements EngineStatsWriter for deletion tests.
type mockEngineStatsWriter struct{}

func (m *mockEngineStatsWriter) IncrementDeletedStats(_ uint, _ int64) error { return nil }

// mockDeletionStatsWriter implements DeletionStatsWriter for deletion tests.
type mockDeletionStatsWriter struct{}

func (m *mockDeletionStatsWriter) IncrementDeletionStats(_ int64) error { return nil }

// mockDiskGroupModeReader implements DiskGroupResolver for deletion tests.
type mockDiskGroupModeReader struct {
	mode        string // If empty, GetByID returns an error (simulates no group found)
	diskGroupID *uint  // Returned by ResolveForItem; nil means no linked group
}

func (m *mockDiskGroupModeReader) GetByID(_ uint) (*db.DiskGroup, error) {
	if m.mode == "" {
		return nil, errors.New("not found")
	}
	return &db.DiskGroup{Mode: m.mode}, nil
}

func (m *mockDiskGroupModeReader) ResolveForItem(_ uint, _ string) (*db.DiskGroup, error) {
	if m.diskGroupID == nil {
		return nil, nil
	}
	return &db.DiskGroup{ID: *m.diskGroupID, Mode: m.mode}, nil
}

func (*mockDiskGroupModeReader) PauseForStuckDeletion(db.StuckDeletion) uint { return 0 }
func (*mockDiskGroupModeReader) ListStuckDeletions() []db.StuckDeletion      { return nil }
func (*mockDiskGroupModeReader) EndStuckDeletion(db.StuckDeletion)           {}

// mockClientResolver implements ClientResolver for deletion tests.
type mockClientResolver struct {
	deleter integrations.MediaDeleter
	config  *db.IntegrationConfig
	err     error
}

func (m *mockClientResolver) GetDeleter(_ uint) (integrations.MediaDeleter, error) {
	if m.err != nil {
		return nil, m.err
	}
	return m.deleter, nil
}

func (m *mockClientResolver) GetIntegrationConfig(_ uint) (*db.IntegrationConfig, error) {
	if m.err != nil {
		return nil, m.err
	}
	if m.config != nil {
		return m.config, nil
	}
	return &db.IntegrationConfig{AddImportExclusion: true}, nil
}

// mockSunsetQueueCleaner implements SunsetQueueCleaner for deletion tests.
type mockSunsetQueueCleaner struct {
	removedIDs   []uint
	unclaimedIDs []uint
	cancelMu     sync.Mutex // the worker and the cancelling caller both remove holds
	cancelledIDs []uint
	holdGone     bool
	claimErr     error
}

func (m *mockSunsetQueueCleaner) RemoveCompleted(id uint) error {
	m.removedIDs = append(m.removedIDs, id)
	return nil
}

func (m *mockSunsetQueueCleaner) UnclaimExpired(id uint) error {
	m.unclaimedIDs = append(m.unclaimedIDs, id)
	return nil
}

func (m *mockSunsetQueueCleaner) CancelHolds(ids []uint) error {
	m.cancelMu.Lock()
	defer m.cancelMu.Unlock()
	m.cancelledIDs = append(m.cancelledIDs, ids...)
	return nil
}

func (m *mockSunsetQueueCleaner) IsClaimed(_ uint) (bool, error) {
	return !m.holdGone, m.claimErr
}

// mockIntegration implements integrations.Integration for deletion tests.
type mockIntegration struct {
	deleteErr   error
	deleteCalls int
}

func (m *mockIntegration) TestConnection() error {
	return nil
}

func (m *mockIntegration) GetDiskSpace() ([]integrations.DiskSpace, error) {
	return nil, nil
}

func (m *mockIntegration) GetRootFolders() ([]string, error) {
	return nil, nil
}

func (m *mockIntegration) GetMediaItems() ([]integrations.MediaItem, error) {
	return nil, nil
}

func (m *mockIntegration) DeleteMediaItem(_ integrations.MediaItem, _ integrations.DeleteOptions) error {
	m.deleteCalls++
	return m.deleteErr
}

// testEventTimeout is the maximum time to wait for events in tests.
// Test pace is an infinite limiter + 0s grace, so this is a safety bound.
const testEventTimeout = 2 * time.Second

// newTestDeletionService constructs a DeletionService with the production
// constructor, then injects an infinite rate limiter and 0s grace so the
// suite is seconds rather than minutes. Production NewDeletionService is
// unchanged (3s limiter, 30s default grace).
func newTestDeletionService(bus *events.EventBus, auditLog *AuditLogService) *DeletionService {
	svc := NewDeletionService(bus, auditLog)
	svc.SetTestPace(rate.NewLimiter(rate.Inf, 1), 0)
	return svc
}

func TestNewDeletionService_KeepsProductionPace(t *testing.T) {
	bus := newTestBus(t)
	svc := NewDeletionService(bus, NewAuditLogService(setupTestDB(t)))

	wantLimit := rate.Every(3 * time.Second)
	if svc.rateLimiter.Limit() != wantLimit {
		t.Errorf("production limiter = %v, want %v", svc.rateLimiter.Limit(), wantLimit)
	}
	if svc.testGraceDelay != nil {
		t.Fatal("production constructor must not set a test grace override")
	}
	if d := svc.getGraceDelay(); d != 30*time.Second {
		t.Errorf("production default grace = %v, want 30s", d)
	}
}

// drainProgressEvent reads from the bus subscription channel until a
// DeletionProgressEvent arrives or the timeout expires.
func drainProgressEvent(t *testing.T, ch chan events.Event) *events.DeletionProgressEvent {
	t.Helper()
	deadline := time.After(testEventTimeout)
	for {
		select {
		case evt := <-ch:
			if pe, ok := evt.(events.DeletionProgressEvent); ok {
				return &pe
			}
			// Ignore other events
		case <-deadline:
			t.Fatal("timeout waiting for DeletionProgressEvent")
			return nil
		}
	}
}

// drainBatchEvent reads from the bus subscription channel until a
// DeletionBatchCompleteEvent arrives or the timeout expires.
func drainBatchEvent(t *testing.T, ch chan events.Event) *events.DeletionBatchCompleteEvent {
	t.Helper()
	deadline := time.After(testEventTimeout)
	for {
		select {
		case evt := <-ch:
			if bce, ok := evt.(events.DeletionBatchCompleteEvent); ok {
				return &bce
			}
			// Ignore other events (DeletionSuccessEvent, DeletionDryRunEvent, etc.)
		case <-deadline:
			t.Fatal("timeout waiting for DeletionBatchCompleteEvent")
			return nil
		}
	}
}

// runSingleJobBatch processes job as a batch of one and returns once the worker
// is idle again. It subscribes before enqueueing because the bus does not replay
// events to late subscribers. It then waits for the drain to end because
// DeletionBatchCompleteEvent is published before the worker resets the batch
// counter, clears the in-flight entry, and flushes deferred audit entries.
func runSingleJobBatch(t *testing.T, svc *DeletionService, bus *events.EventBus, job deleteJob) {
	t.Helper()
	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	svc.SignalBatchSize(1)
	if err := svc.enqueue(job); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}
	drainBatchEvent(t, ch)

	deadline := time.Now().Add(testEventTimeout)
	for svc.processing.Load() {
		if time.Now().After(deadline) {
			t.Fatal("timeout waiting for deletion worker to become idle")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestDeletionService_SignalBatchSize_Zero(t *testing.T) {
	bus := newTestBus(t)
	auditLog := NewAuditLogService(setupTestDB(t))
	svc := newTestDeletionService(bus, auditLog)

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	// SignalBatchSize(0) should immediately publish DeletionBatchCompleteEvent
	svc.SignalBatchSize(0)

	bce := drainBatchEvent(t, ch)
	if bce.Succeeded != 0 {
		t.Errorf("expected Succeeded=0, got %d", bce.Succeeded)
	}
	if bce.Failed != 0 {
		t.Errorf("expected Failed=0, got %d", bce.Failed)
	}
}

func TestDeletionService_BatchTracking_AllSuccess(t *testing.T) {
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

	svc.Start()
	defer svc.Stop()

	// Signal 3 items in this batch
	svc.SignalBatchSize(3)

	// Queue 3 jobs (dry-run mode — deletionsEnabled is false)
	for i := 0; i < 3; i++ {
		job := deleteJob{
			Client: &mockIntegration{},
			Item: integrations.MediaItem{
				Title:      fmt.Sprintf("Serenity-%d", i),
				ExternalID: fmt.Sprintf("Serenity-%d", i),
				Type:       "movie",
				SizeBytes:  1024 * 1024 * 100,
			},
		}
		if err := svc.enqueue(job); err != nil {
			t.Fatalf("enqueue returned error: %v", err)
		}
	}

	bce := drainBatchEvent(t, ch)
	if bce.Succeeded != 3 {
		t.Errorf("expected Succeeded=3, got %d", bce.Succeeded)
	}
	if bce.Failed != 0 {
		t.Errorf("expected Failed=0, got %d", bce.Failed)
	}
}

func TestDeletionService_BatchTracking_MixedSuccessFailure(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, deletionQueueDelaySeconds: 1},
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

	svc.Start()
	defer svc.Stop()

	// Signal 3 items
	svc.SignalBatchSize(3)

	// Queue 2 success + 1 failure
	for i := 0; i < 2; i++ {
		job := deleteJob{
			Client: &mockIntegration{deleteErr: nil},
			Item: integrations.MediaItem{
				Title:      fmt.Sprintf("Serenity-%d", i),
				ExternalID: fmt.Sprintf("Serenity-%d", i),
				Type:       "movie",
				SizeBytes:  1024 * 1024 * 50,
			},
		}
		if err := svc.enqueue(job); err != nil {
			t.Fatalf("enqueue returned error: %v", err)
		}
	}

	// Queue 1 failure
	failJob := deleteJob{
		Client: &mockIntegration{deleteErr: errMockDelete},
		Item: integrations.MediaItem{
			Title:      "Firefly",
			ExternalID: "Firefly",
			Type:       "show",
			SizeBytes:  1024 * 1024 * 200,
		},
	}
	if err := svc.enqueue(failJob); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	bce := drainBatchEvent(t, ch)
	if bce.Succeeded != 2 {
		t.Errorf("expected Succeeded=2, got %d", bce.Succeeded)
	}
	if bce.Failed != 1 {
		t.Errorf("expected Failed=1, got %d", bce.Failed)
	}
}

func TestDeletionService_BatchTracking_CorrectCounts(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, deletionQueueDelaySeconds: 1},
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

	svc.Start()
	defer svc.Stop()

	// Signal 5 items: 3 succeed, 2 fail
	svc.SignalBatchSize(5)

	for i := 0; i < 3; i++ {
		_ = svc.enqueue(deleteJob{
			Client: &mockIntegration{deleteErr: nil},
			Item: integrations.MediaItem{
				Title:      fmt.Sprintf("Serenity-%d", i),
				ExternalID: fmt.Sprintf("Serenity-%d", i),
				Type:       "movie",
				SizeBytes:  int64(i+1) * 1024 * 1024 * 10,
			},
		})
	}
	for i := 0; i < 2; i++ {
		_ = svc.enqueue(deleteJob{
			Client: &mockIntegration{deleteErr: errMockDelete},
			Item: integrations.MediaItem{
				Title:      fmt.Sprintf("Firefly-%d", i),
				ExternalID: fmt.Sprintf("Firefly-%d", i),
				Type:       "show",
				SizeBytes:  1024 * 1024 * 5,
			},
		})
	}

	bce := drainBatchEvent(t, ch)
	if bce.Succeeded != 3 {
		t.Errorf("expected Succeeded=3, got %d", bce.Succeeded)
	}
	if bce.Failed != 2 {
		t.Errorf("expected Failed=2, got %d", bce.Failed)
	}
}

func TestDeletionService_Stop_ReleasesQueueDuringGracePeriod(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := newTestDeletionService(bus, NewAuditLogService(database))
	cleaner := &mockSunsetQueueCleaner{}
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{},
		Clients:       &mockClientResolver{},
		SunsetCleaner: cleaner,
	})
	svc.SetTestPace(rate.NewLimiter(rate.Inf, 1), time.Hour)
	svc.Start()

	client := &mockIntegration{}
	jobs := []deleteJob{
		{Client: client, Score: 0.9, Item: integrations.MediaItem{Title: "Serenity", ExternalID: "Serenity", Type: "movie", SizeBytes: 100}},
		{Client: client, Score: 0.5, Item: integrations.MediaItem{Title: "Firefly", ExternalID: "Firefly", Type: "show", SizeBytes: 100}, SunsetQueueItemID: 42},
	}
	for _, job := range jobs {
		if err := svc.enqueue(job); err != nil {
			t.Fatalf("enqueue returned error: %v", err)
		}
	}

	svc.Stop()

	if client.deleteCalls != 0 {
		t.Errorf("Stop deleted %d item(s) still in their grace period", client.deleteCalls)
	}
	if svc.QueueLen() != 0 {
		t.Errorf("expected empty queue after Stop, got %d", svc.QueueLen())
	}
	// Without the unclaim, the sunset scan would skip this item forever.
	if len(cleaner.unclaimedIDs) != 1 || cleaner.unclaimedIDs[0] != 42 {
		t.Errorf("unclaimed sunset IDs = %v, want [42]", cleaner.unclaimedIDs)
	}
	var auditCount int64
	if err := database.Model(&db.AuditLogEntry{}).Count(&auditCount).Error; err != nil {
		t.Fatalf("count audit entries: %v", err)
	}
	if auditCount != 0 {
		t.Errorf("expected no audit entries for released jobs, got %d", auditCount)
	}
}

// If shutdown released a cancelled item for retry, the next sunset scan would
// queue it for deletion again.
func TestDeletionService_Stop_RemovesHoldsOfCancelledItems(t *testing.T) {
	svc := newTestDeletionService(newTestBus(t), NewAuditLogService(setupTestDB(t)))
	cleaner := &mockSunsetQueueCleaner{}
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{},
		Clients:       &mockClientResolver{},
		SunsetCleaner: cleaner,
	})
	svc.SetTestPace(rate.NewLimiter(rate.Inf, 1), time.Hour)
	svc.Start()

	client := &mockIntegration{}
	jobs := []deleteJob{
		{Client: client, Score: 0.9, Item: integrations.MediaItem{Title: "Serenity", ExternalID: "Serenity", Type: "movie", SizeBytes: 100}, SunsetQueueItemID: 41},
		{Client: client, Score: 0.5, Item: integrations.MediaItem{Title: "Firefly", ExternalID: "Firefly", Type: "show", SizeBytes: 100}, SunsetQueueItemID: 42},
	}
	for _, job := range jobs {
		if err := svc.enqueue(job); err != nil {
			t.Fatalf("enqueue returned error: %v", err)
		}
	}
	if !svc.CancelDeletion(nil, 0, "Serenity") {
		t.Fatal("expected the queued item to be cancelled")
	}

	svc.Stop()

	if client.deleteCalls != 0 {
		t.Errorf("Stop deleted %d item(s) still in their grace period", client.deleteCalls)
	}
	if len(cleaner.unclaimedIDs) != 1 || cleaner.unclaimedIDs[0] != 42 {
		t.Errorf("unclaimed sunset IDs = %v, want only the uncancelled [42]", cleaner.unclaimedIDs)
	}
	if !slices.Contains(cleaner.cancelledIDs, 41) || slices.Contains(cleaner.cancelledIDs, 42) {
		t.Errorf("removed sunset holds = %v, want only the cancelled 41", cleaner.cancelledIDs)
	}
}

func TestDeletionService_ProgressEvent_DryRun(t *testing.T) {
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

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	job := deleteJob{
		Client: &mockIntegration{},
		Item: integrations.MediaItem{
			Title:      "Serenity",
			ExternalID: "Serenity",
			Type:       "movie",
			SizeBytes:  1024 * 1024 * 100,
		},
		Score: 0.72,
	}
	if err := svc.enqueue(job); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	pe := drainProgressEvent(t, ch)
	if pe.Succeeded != 1 {
		t.Errorf("expected Succeeded=1, got %d", pe.Succeeded)
	}
	if pe.Failed != 0 {
		t.Errorf("expected Failed=0, got %d", pe.Failed)
	}
	if pe.Processed != 1 {
		t.Errorf("expected Processed=1, got %d", pe.Processed)
	}
	if pe.BatchTotal != 1 {
		t.Errorf("expected BatchTotal=1, got %d", pe.BatchTotal)
	}

	// Verify audit log entry contains the score from the deleteJob
	var entry db.AuditLogEntry
	if err := database.First(&entry).Error; err != nil {
		t.Fatalf("Expected audit log entry: %v", err)
	}
	if entry.Score != 0.72 {
		t.Errorf("expected audit log score 0.72, got %f", entry.Score)
	}
}

func TestDeletionService_ProgressEvent_ActualDeletion(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, deletionQueueDelaySeconds: 1},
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

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	job := deleteJob{
		Client: &mockIntegration{deleteErr: nil},
		Item: integrations.MediaItem{
			Title:      "Serenity",
			ExternalID: "Serenity",
			Type:       "movie",
			SizeBytes:  1024 * 1024 * 50,
		},
		Score: 0.91,
	}
	if err := svc.enqueue(job); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	pe := drainProgressEvent(t, ch)
	if pe.Succeeded != 1 {
		t.Errorf("expected Succeeded=1, got %d", pe.Succeeded)
	}
	if pe.Failed != 0 {
		t.Errorf("expected Failed=0, got %d", pe.Failed)
	}
	if pe.Processed != 1 {
		t.Errorf("expected Processed=1, got %d", pe.Processed)
	}
	if pe.BatchTotal != 1 {
		t.Errorf("expected BatchTotal=1, got %d", pe.BatchTotal)
	}

	// Verify audit log entry contains the score from the deleteJob
	var entry db.AuditLogEntry
	if err := database.First(&entry).Error; err != nil {
		t.Fatalf("Expected audit log entry: %v", err)
	}
	if entry.Score != 0.91 {
		t.Errorf("expected audit log score 0.91, got %f", entry.Score)
	}
}

func TestDeletionService_ForceDryRun_OverridesDeletionsEnabled(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, deletionQueueDelaySeconds: 1},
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

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	// ForceDryRun=true should cause a dry-delete even though DeletionsEnabled=true
	job := deleteJob{
		Client:      &mockIntegration{deleteErr: nil},
		Item:        integrations.MediaItem{Title: "Serenity", ExternalID: "Serenity", Type: "movie", SizeBytes: 1024 * 1024 * 100},
		ForceDryRun: true,
	}
	if err := svc.enqueue(job); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	// Should receive DeletionDryRunEvent, not DeletionSuccessEvent
	deadline := time.After(testEventTimeout)
	gotDryRun := false
	for {
		select {
		case evt := <-ch:
			switch evt.(type) {
			case events.DeletionDryRunEvent:
				gotDryRun = true
			case events.DeletionSuccessEvent:
				t.Fatal("Expected DeletionDryRunEvent but got DeletionSuccessEvent — ForceDryRun was not honoured")
			case events.DeletionBatchCompleteEvent:
				if !gotDryRun {
					t.Fatal("Batch completed without DeletionDryRunEvent")
				}
				return // test passed
			}
		case <-deadline:
			t.Fatal("timeout waiting for events")
		}
	}
}

func TestDeletionService_NoDryRun_WhenDeletionsDisabled(t *testing.T) {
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

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	// ForceDryRun=false, but DeletionsEnabled=false → should dry-delete
	job := deleteJob{
		Client:      &mockIntegration{deleteErr: nil},
		Item:        integrations.MediaItem{Title: "Firefly", ExternalID: "Firefly", Type: "show", SizeBytes: 1024 * 1024 * 200},
		ForceDryRun: false,
	}
	if err := svc.enqueue(job); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	// Should receive DeletionDryRunEvent, not DeletionSuccessEvent
	deadline := time.After(testEventTimeout)
	gotDryRun := false
	for {
		select {
		case evt := <-ch:
			switch evt.(type) {
			case events.DeletionDryRunEvent:
				gotDryRun = true
			case events.DeletionSuccessEvent:
				t.Fatal("Expected DeletionDryRunEvent but got DeletionSuccessEvent")
			case events.DeletionBatchCompleteEvent:
				if !gotDryRun {
					t.Fatal("Batch completed without DeletionDryRunEvent")
				}
				return // test passed
			}
		case <-deadline:
			t.Fatal("timeout waiting for events")
		}
	}
}

// ---------------------------------------------------------------------------
// Cancellation tests
// ---------------------------------------------------------------------------

func TestDeletionService_CancelDeletion_ReturnsTrue_WhenItemInQueue(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, deletionQueueDelaySeconds: 1},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{},
		Clients:       &mockClientResolver{},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	// Queue an item (service NOT started — item stays in channel and tracking slice)
	job := deleteJob{
		Client: &mockIntegration{},
		Item: integrations.MediaItem{
			Title:         "Firefly",
			ExternalID:    "Firefly",
			Type:          "show",
			SizeBytes:     1024 * 1024 * 200,
			IntegrationID: 1,
		},
	}
	if err := svc.enqueue(job); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	if !svc.CancelDeletion(nil, 1, "Firefly") {
		t.Error("CancelDeletion returned false; expected true when item is in queue")
	}

	if !svc.IsCancelled(nil, 1, "Firefly") {
		t.Error("IsCancelled returned false after CancelDeletion")
	}
}

func TestDeletionService_CancelDeletion_ReturnsFalse_WhenNotInQueue(t *testing.T) {
	bus := newTestBus(t)
	auditLog := NewAuditLogService(setupTestDB(t))
	svc := newTestDeletionService(bus, auditLog)

	if svc.CancelDeletion(nil, 0, "Serenity") {
		t.Error("CancelDeletion returned true; expected false when item is not in queue")
	}
}

func TestDeletionService_ProcessJob_SkipsCancelledItem(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, deletionQueueDelaySeconds: 1},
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

	// Tiny grace gives the test time to mark the job cancelled before drain.
	svc.SetTestPace(rate.NewLimiter(rate.Inf, 1), 50*time.Millisecond)

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	// Queue a job, then cancel before the worker processes it.
	job := deleteJob{
		Client: &mockIntegration{deleteErr: nil},
		Item: integrations.MediaItem{
			Title:         "Firefly",
			ExternalID:    "Firefly",
			Type:          "show",
			SizeBytes:     1024 * 1024 * 200,
			IntegrationID: 1,
		},
	}
	if err := svc.enqueue(job); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	// Mark as cancelled
	svc.cancelled.Store(job.key(), cancelItem)

	// Wait for events — should get DeletionCancelledEvent, NOT DeletionSuccessEvent
	deadline := time.After(testEventTimeout)
	gotCancelled := false
	for {
		select {
		case evt := <-ch:
			switch evt.(type) {
			case events.DeletionCancelledEvent:
				gotCancelled = true
			case events.DeletionSuccessEvent:
				t.Fatal("Expected DeletionCancelledEvent but got DeletionSuccessEvent")
			case events.DeletionBatchCompleteEvent:
				if !gotCancelled {
					t.Fatal("Batch completed without DeletionCancelledEvent")
				}
				// Verify audit log entry was created
				var entry db.AuditLogEntry
				if err := database.Where("action = ?", db.ActionCancelled).First(&entry).Error; err != nil {
					t.Fatalf("Expected cancelled audit log entry: %v", err)
				}
				if entry.MediaName != "Firefly" {
					t.Errorf("Expected media name 'Firefly', got %q", entry.MediaName)
				}
				return // test passed
			}
		case <-deadline:
			t.Fatal("timeout waiting for events")
		}
	}
}

func TestDeletionService_ListQueuedItems_ReturnsSnapshot(t *testing.T) {
	bus := newTestBus(t)
	auditLog := NewAuditLogService(setupTestDB(t))
	svc := newTestDeletionService(bus, auditLog)

	// Empty initially
	items := svc.ListQueuedItems()
	if len(items) != 0 {
		t.Errorf("expected 0 queued items initially, got %d", len(items))
	}

	// Queue two items (service NOT started — items stay in tracking slice)
	_ = svc.enqueue(deleteJob{
		Client: &mockIntegration{},
		Item:   integrations.MediaItem{Title: "Firefly", ExternalID: "Firefly", Type: "show", SizeBytes: 100, IntegrationID: 1},
	})
	_ = svc.enqueue(deleteJob{
		Client: &mockIntegration{},
		Item:   integrations.MediaItem{Title: "Serenity", ExternalID: "Serenity", Type: "movie", SizeBytes: 200, IntegrationID: 2},
	})

	items = svc.ListQueuedItems()
	if len(items) != 2 {
		t.Fatalf("expected 2 queued items, got %d", len(items))
	}
	if items[0].MediaName != "Firefly" {
		t.Errorf("expected first item 'Firefly', got %q", items[0].MediaName)
	}
	if items[1].MediaName != "Serenity" {
		t.Errorf("expected second item 'Serenity', got %q", items[1].MediaName)
	}

	// Verify snapshot isolation — mutating returned slice doesn't affect internal state
	items[0].MediaName = "modified"
	fresh := svc.ListQueuedItems()
	if fresh[0].MediaName != "Firefly" {
		t.Error("ListQueuedItems did not return a copy; internal state was mutated")
	}
}

func TestDeletionService_SignalBatchSize_PreservesCancelledSet(t *testing.T) {
	bus := newTestBus(t)
	auditLog := NewAuditLogService(setupTestDB(t))
	svc := newTestDeletionService(bus, auditLog)

	// Add an item to queue and cancel it
	_ = svc.enqueue(deleteJob{
		Client: &mockIntegration{},
		Item:   integrations.MediaItem{Title: "Firefly", ExternalID: "Firefly", Type: "show", SizeBytes: 100},
	})
	svc.CancelDeletion(nil, 0, "Firefly")

	if !svc.IsCancelled(nil, 0, "Firefly") {
		t.Fatal("expected IsCancelled=true before SignalBatchSize")
	}

	// Drain the batch complete event from SignalBatchSize(0)
	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	svc.SignalBatchSize(0)

	if !svc.IsCancelled(nil, 0, "Firefly") {
		t.Error("expected IsCancelled=true after SignalBatchSize; skip-list must survive until processJob")
	}
}

func TestDeletionService_CancelDeletion_InFlight(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, deletionQueueDelaySeconds: 1},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{},
		Clients:       &mockClientResolver{},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	mock := &mockIntegration{}
	if err := svc.enqueue(deleteJob{
		Client: mock,
		Item:   integrations.MediaItem{Title: "Firefly", ExternalID: "Firefly", Type: "show", SizeBytes: 100, IntegrationID: 1},
	}); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	job, ok := svc.dequeueJob()
	if !ok {
		t.Fatal("expected dequeued job")
	}

	if svc.CancelDeletion(nil, 1, "Firefly") != true {
		t.Fatal("expected CancelDeletion to succeed for an in-flight job")
	}
	if !svc.IsCancelled(nil, 1, "Firefly") {
		t.Fatal("expected IsCancelled=true after cancelling in-flight job")
	}

	svc.processJob(job)

	if mock.deleteCalls != 0 {
		t.Errorf("expected in-flight cancel to skip deletion, got %d delete calls", mock.deleteCalls)
	}

	var cancelled []db.AuditLogEntry
	database.Where("action = ?", db.ActionCancelled).Find(&cancelled)
	if len(cancelled) != 1 {
		t.Errorf("expected 1 cancelled audit entry, got %d", len(cancelled))
	}
}

func TestDeletionService_ProgressEvent_Failure(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, deletionQueueDelaySeconds: 1},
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

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	job := deleteJob{
		Client: &mockIntegration{deleteErr: errMockDelete},
		Item: integrations.MediaItem{
			Title:      "Firefly",
			ExternalID: "Firefly",
			Type:       "show",
			SizeBytes:  1024 * 1024 * 200,
		},
	}
	if err := svc.enqueue(job); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	pe := drainProgressEvent(t, ch)
	if pe.Succeeded != 0 {
		t.Errorf("expected Succeeded=0, got %d", pe.Succeeded)
	}
	if pe.Failed != 1 {
		t.Errorf("expected Failed=1, got %d", pe.Failed)
	}
	if pe.Processed != 1 {
		t.Errorf("expected Processed=1, got %d", pe.Processed)
	}
	if pe.BatchTotal != 1 {
		t.Errorf("expected BatchTotal=1, got %d", pe.BatchTotal)
	}
}

func TestDeletionService_DryRunsAreAppended(t *testing.T) {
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

	svc.Start()
	defer svc.Stop()

	// Queue the same item twice — every run is recorded
	for i := 0; i < 2; i++ {
		runSingleJobBatch(t, svc, bus, deleteJob{
			Client:      nil,
			Item:        integrations.MediaItem{Title: "Serenity", ExternalID: "Serenity", Type: "movie", SizeBytes: 1024 * 1024 * 100},
			Score:       float64(i+1) * 0.3,
			ForceDryRun: true,
		})
	}

	// Verify: 2 audit entries (append-only semantics)
	var count int64
	database.Model(&db.AuditLogEntry{}).Count(&count)
	if count != 2 {
		t.Errorf("expected 2 audit entries (append), got %d", count)
	}
}

func TestDeletionService_NilClient_DryRunSucceeds(t *testing.T) {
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

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	// Queue a job with nil client in dry-run mode — should succeed
	job := deleteJob{
		Client:      nil,
		Item:        integrations.MediaItem{Title: "Serenity", ExternalID: "Serenity", Type: "movie", SizeBytes: 1024 * 1024 * 100},
		Score:       0.65,
		ForceDryRun: true,
	}
	if err := svc.enqueue(job); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	// Should get DeletionDryRunEvent (not a failure)
	deadline := time.After(testEventTimeout)
	gotDryRun := false
	for {
		select {
		case evt := <-ch:
			switch evt.(type) {
			case events.DeletionDryRunEvent:
				gotDryRun = true
			case events.DeletionFailedEvent:
				t.Fatal("Expected DeletionDryRunEvent but got DeletionFailedEvent — nil client should not fail dry-run")
			case events.DeletionBatchCompleteEvent:
				if !gotDryRun {
					t.Fatal("Batch completed without DeletionDryRunEvent")
				}
				// Verify audit entry was created
				var entry db.AuditLogEntry
				if err := database.First(&entry).Error; err != nil {
					t.Fatalf("Expected audit log entry: %v", err)
				}
				if entry.Action != db.ActionDryDelete {
					t.Errorf("expected action %q, got %q", db.ActionDryDelete, entry.Action)
				}
				return
			}
		case <-deadline:
			t.Fatal("timeout waiting for events")
		}
	}
}

func TestDeletionService_NilClient_ActualDeletion_Fails(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, deletionQueueDelaySeconds: 1},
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

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	// Queue a job with nil client AND deletions enabled, ForceDryRun=false
	// This should hit the nil-safety check and count as a failure
	job := deleteJob{
		Client:      nil,
		Item:        integrations.MediaItem{Title: "Firefly", ExternalID: "Firefly", Type: "show", SizeBytes: 1024 * 1024 * 200},
		ForceDryRun: false,
	}
	if err := svc.enqueue(job); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	bce := drainBatchEvent(t, ch)
	if bce.Succeeded != 0 {
		t.Errorf("expected Succeeded=0, got %d", bce.Succeeded)
	}
	if bce.Failed != 1 {
		t.Errorf("expected Failed=1, got %d", bce.Failed)
	}

	// Verify no audit entry was created (nil client fails before logging)
	var count int64
	database.Model(&db.AuditLogEntry{}).Count(&count)
	if count != 0 {
		t.Errorf("expected 0 audit entries for nil client failure, got %d", count)
	}
}

func TestDeletionService_Enqueue_PublishesDeletionQueuedEvent(t *testing.T) {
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

	// Don't start the worker — we only want to verify the enqueue event,
	// not the downstream processing events.
	job := deleteJob{
		Client: &mockIntegration{},
		Item: integrations.MediaItem{
			Title:         "Serenity",
			ExternalID:    "Serenity",
			Type:          "movie",
			SizeBytes:     1024 * 1024 * 100,
			IntegrationID: 7,
		},
	}
	if err := svc.enqueue(job); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	// Read the first event — should be DeletionQueuedEvent
	deadline := time.After(2 * time.Second)
	select {
	case evt := <-ch:
		qe, ok := evt.(events.DeletionQueuedEvent)
		if !ok {
			t.Fatalf("expected DeletionQueuedEvent, got %T", evt)
		}
		if qe.MediaName != "Serenity" {
			t.Errorf("expected MediaName=%q, got %q", "Serenity", qe.MediaName)
		}
		if qe.MediaType != "movie" {
			t.Errorf("expected MediaType=%q, got %q", "movie", qe.MediaType)
		}
		if qe.SizeBytes != 1024*1024*100 {
			t.Errorf("expected SizeBytes=%d, got %d", 1024*1024*100, qe.SizeBytes)
		}
		if qe.IntegrationID != 7 {
			t.Errorf("expected IntegrationID=%d, got %d", 7, qe.IntegrationID)
		}
	case <-deadline:
		t.Fatal("timeout waiting for DeletionQueuedEvent")
	}
}

// ---------------------------------------------------------------------------
// Grace period tests
// ---------------------------------------------------------------------------

func TestDeletionService_GracePeriod_StartsOnQueue(t *testing.T) {
	bus := newTestBus(t)
	auditLog := NewAuditLogService(setupTestDB(t))
	svc := newTestDeletionService(bus, auditLog)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: false, deletionQueueDelaySeconds: 2},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{},
		Clients:       &mockClientResolver{},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})
	// Observable remaining time needs a non-zero grace; keep the limiter instant.
	svc.SetTestPace(rate.NewLimiter(rate.Inf, 1), 2*time.Second)
	svc.Start()
	defer svc.Stop()

	_ = svc.enqueue(deleteJob{
		Client: &mockIntegration{},
		Item:   integrations.MediaItem{Title: "Firefly", ExternalID: "Firefly", Type: "show", SizeBytes: 100},
	})

	active, remaining, queueSize := svc.GracePeriodState()
	if !active {
		t.Error("expected grace period to be active after queueing")
	}
	if remaining <= 0 {
		t.Error("expected remaining seconds > 0")
	}
	if queueSize != 1 {
		t.Errorf("expected queueSize=1, got %d", queueSize)
	}
}

func TestDeletionService_GracePeriod_ExpiresAndProcesses(t *testing.T) {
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

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	_ = svc.enqueue(deleteJob{
		Client: &mockIntegration{},
		Item:   integrations.MediaItem{Title: "Serenity", ExternalID: "Serenity", Type: "movie", SizeBytes: 100},
	})

	pe := drainProgressEvent(t, ch)
	if pe.Succeeded != 1 {
		t.Errorf("expected Succeeded=1, got %d", pe.Succeeded)
	}
}

func TestDeletionService_ClearQueue_CancelsAll(t *testing.T) {
	bus := newTestBus(t)
	auditLog := NewAuditLogService(setupTestDB(t))
	svc := newTestDeletionService(bus, auditLog)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: false, deletionQueueDelaySeconds: 30},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{},
		Clients:       &mockClientResolver{},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	// Queue 3 items without starting the worker
	for i := 0; i < 3; i++ {
		_ = svc.enqueue(deleteJob{
			Client: &mockIntegration{},
			Item:   integrations.MediaItem{Title: fmt.Sprintf("Firefly-%d", i), ExternalID: fmt.Sprintf("Firefly-%d", i), Type: "show", SizeBytes: 100},
		})
	}

	if len(svc.ListQueuedItems()) != 3 {
		t.Fatalf("expected 3 queued items, got %d", len(svc.ListQueuedItems()))
	}

	count := svc.ClearQueue()
	if count != 3 {
		t.Errorf("expected ClearQueue to return 3, got %d", count)
	}

	// Items are still in the queue but marked for cancellation
	if !svc.IsCancelled(nil, 0, "Firefly-0") {
		t.Error("expected items to be marked as cancelled after ClearQueue")
	}

	// Grace period should be inactive
	active, _, _ := svc.GracePeriodState()
	if active {
		t.Error("expected grace period to be inactive after ClearQueue")
	}
}

func TestDeletionService_GracePeriodState_InactiveByDefault(t *testing.T) {
	bus := newTestBus(t)
	auditLog := NewAuditLogService(setupTestDB(t))
	svc := newTestDeletionService(bus, auditLog)

	active, remaining, queueSize := svc.GracePeriodState()
	if active {
		t.Error("expected grace period to be inactive initially")
	}
	if remaining != 0 {
		t.Errorf("expected remaining=0, got %d", remaining)
	}
	if queueSize != 0 {
		t.Errorf("expected queueSize=0, got %d", queueSize)
	}
}

// ---------------------------------------------------------------------------
// Snooze tests (approval service)
// ---------------------------------------------------------------------------

func TestApprovalService_CreateSnoozedEntry_New(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := approval.NewApprovalService(database, bus)

	// Create an integration first (FK constraint)
	integration := db.IntegrationConfig{
		Type: "sonarr", Name: "Test Sonarr", URL: "http://localhost:8989", APIKey: "test-key",
	}
	if err := database.Create(&integration).Error; err != nil {
		t.Fatalf("failed to create integration: %v", err)
	}

	snoozedUntil, err := svc.CreateSnoozedEntry("Firefly", "show", integration.ID, "ext-1", nil, 24)
	if err != nil {
		t.Fatalf("CreateSnoozedEntry failed: %v", err)
	}
	if snoozedUntil == nil {
		t.Fatal("expected non-nil snoozedUntil")
	}

	// Verify the entry was created
	var entry db.ApprovalQueueItem
	if err := database.Where("media_name = ? AND media_type = ?", "Firefly", "show").First(&entry).Error; err != nil {
		t.Fatalf("expected entry in DB: %v", err)
	}
	if entry.Status != db.StatusRejected {
		t.Errorf("expected status=%q, got %q", db.StatusRejected, entry.Status)
	}
	if entry.SnoozedUntil == nil {
		t.Error("expected SnoozedUntil to be set")
	}
	if entry.DiskGroupID != nil {
		t.Errorf("expected nil DiskGroupID for global snooze, got %v", entry.DiskGroupID)
	}
}

func TestApprovalService_CreateSnoozedEntry_PersistsDiskGroupID(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := approval.NewApprovalService(database, bus)

	integration := db.IntegrationConfig{
		Type: "sonarr", Name: "Test Sonarr", URL: "http://localhost:8989", APIKey: "test-key",
	}
	if err := database.Create(&integration).Error; err != nil {
		t.Fatalf("failed to create integration: %v", err)
	}
	dg := db.DiskGroup{MountPath: "/mnt/media", TotalBytes: 1000, UsedBytes: 800, ThresholdPct: 80, TargetPct: 70}
	if err := database.Create(&dg).Error; err != nil {
		t.Fatalf("failed to create disk group: %v", err)
	}
	dgID := dg.ID

	if _, err := svc.CreateSnoozedEntry("Firefly", "show", integration.ID, "ext-1", &dgID, 24); err != nil {
		t.Fatalf("CreateSnoozedEntry failed: %v", err)
	}

	var entry db.ApprovalQueueItem
	if err := database.Where("media_name = ? AND media_type = ?", "Firefly", "show").First(&entry).Error; err != nil {
		t.Fatalf("expected entry in DB: %v", err)
	}
	if entry.DiskGroupID == nil || *entry.DiskGroupID != dgID {
		t.Errorf("expected DiskGroupID=%d, got %v", dgID, entry.DiskGroupID)
	}
}

func TestApprovalService_CreateSnoozedEntry_UpdatesExisting(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := approval.NewApprovalService(database, bus)

	// Create an integration first (FK constraint)
	integration := db.IntegrationConfig{
		Type: "radarr", Name: "Test Radarr", URL: "http://localhost:7878", APIKey: "test-key",
	}
	if err := database.Create(&integration).Error; err != nil {
		t.Fatalf("failed to create integration: %v", err)
	}

	// Create a pending entry first
	entry := db.ApprovalQueueItem{
		MediaName:     "Serenity",
		MediaType:     "movie",
		IntegrationID: integration.ID,
		ExternalID:    "ext-1",
		Status:        db.StatusPending,
	}
	if err := database.Create(&entry).Error; err != nil {
		t.Fatalf("failed to create entry: %v", err)
	}

	// Snooze it
	snoozedUntil, err := svc.CreateSnoozedEntry("Serenity", "movie", integration.ID, "ext-1", nil, 48)
	if err != nil {
		t.Fatalf("CreateSnoozedEntry failed: %v", err)
	}
	if snoozedUntil == nil {
		t.Fatal("expected non-nil snoozedUntil")
	}

	// Verify it was updated (not duplicated)
	var count int64
	database.Model(&db.ApprovalQueueItem{}).Where("media_name = ?", "Serenity").Count(&count)
	if count != 1 {
		t.Errorf("expected 1 entry, got %d", count)
	}

	var updated db.ApprovalQueueItem
	database.Where("media_name = ?", "Serenity").First(&updated)
	if updated.Status != db.StatusRejected {
		t.Errorf("expected status=%q, got %q", db.StatusRejected, updated.Status)
	}
}

// ---------------------------------------------------------------------------
// Dry-run return-to-approval-queue tests
// ---------------------------------------------------------------------------

// mockApprovalReturner records calls to ReturnToPending and RemoveEntry for test assertions.
type mockApprovalReturner struct {
	returnedIDs []uint
	removedIDs  []uint
}

func (m *mockApprovalReturner) ReturnToPending(entryID uint) error {
	m.returnedIDs = append(m.returnedIDs, entryID)
	return nil
}

func (m *mockApprovalReturner) RemoveEntry(entryID uint) error {
	m.removedIDs = append(m.removedIDs, entryID)
	return nil
}

// mockApprovalSnoozer is a no-op implementation of ApprovalSnoozer for tests
// that don't exercise the snooze path.
type mockApprovalSnoozer struct {
	calledName          string
	calledType          string
	calledIntegrationID uint
	calledExternalID    string
	calledDiskGroupID   *uint
	calledDuration      int
}

func (m *mockApprovalSnoozer) CreateSnoozedEntry(name, mediaType string, integrationID uint, externalID string, diskGroupID *uint, duration int) (*time.Time, error) {
	m.calledName = name
	m.calledType = mediaType
	m.calledIntegrationID = integrationID
	m.calledExternalID = externalID
	m.calledDiskGroupID = diskGroupID
	m.calledDuration = duration
	t := time.Now().Add(time.Duration(duration) * time.Hour)
	return &t, nil
}

func TestDeletionService_DryRun_ReturnsToPending_WhenApprovalEntrySet(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	returner := &mockApprovalReturner{}
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: false, deletionQueueDelaySeconds: 1},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      returner,
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{},
		Clients:       &mockClientResolver{},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	// Queue a job with ApprovalEntryID set (simulates ExecuteApproval flow)
	job := deleteJob{
		Client:          nil,
		Item:            integrations.MediaItem{Title: "Firefly", ExternalID: "Firefly", Type: "show", SizeBytes: 1024 * 1024 * 200},
		ForceDryRun:     true,
		ApprovalEntryID: 42,
	}
	if err := svc.enqueue(job); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	// Wait for batch completion
	drainBatchEvent(t, ch)

	// Verify ReturnToPending was called with the correct entry ID
	if len(returner.returnedIDs) != 1 {
		t.Fatalf("expected 1 ReturnToPending call, got %d", len(returner.returnedIDs))
	}
	if returner.returnedIDs[0] != 42 {
		t.Errorf("expected ReturnToPending(42), got ReturnToPending(%d)", returner.returnedIDs[0])
	}
}

func TestDeletionService_DryRun_DoesNotReturn_WhenNoApprovalEntry(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	returner := &mockApprovalReturner{}
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: false, deletionQueueDelaySeconds: 1},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      returner,
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{},
		Clients:       &mockClientResolver{},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	// Queue a job WITHOUT ApprovalEntryID (normal engine-driven dry-run)
	job := deleteJob{
		Client:          nil,
		Item:            integrations.MediaItem{Title: "Serenity", ExternalID: "Serenity", Type: "movie", SizeBytes: 1024 * 1024 * 100},
		ForceDryRun:     true,
		ApprovalEntryID: 0, // Not from approval queue
	}
	if err := svc.enqueue(job); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	drainBatchEvent(t, ch)

	// ReturnToPending should NOT have been called
	if len(returner.returnedIDs) != 0 {
		t.Errorf("expected 0 ReturnToPending calls for non-approval job, got %d", len(returner.returnedIDs))
	}
}

func TestDeletionService_DryRun_UnclaimsSunsetHold(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	cleaner := &mockSunsetQueueCleaner{}
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: false, executionMode: db.ModeSunset, deletionQueueDelaySeconds: 1},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{mode: db.ModeSunset},
		Clients:       &mockClientResolver{},
		SunsetCleaner: cleaner,
	})

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	job := deleteJob{
		Client:            nil,
		Item:              integrations.MediaItem{Title: "Firefly", ExternalID: "Firefly", Type: "show", SizeBytes: 1024, IntegrationID: 7},
		ForceDryRun:       true,
		SunsetQueueItemID: 88,
		EnqueuedMode:      db.ModeSunset,
	}
	if err := svc.enqueue(job); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	drainBatchEvent(t, ch)

	if len(cleaner.unclaimedIDs) != 1 {
		t.Fatalf("expected 1 UnclaimExpired call, got %d", len(cleaner.unclaimedIDs))
	}
	if cleaner.unclaimedIDs[0] != 88 {
		t.Errorf("expected UnclaimExpired(88), got UnclaimExpired(%d)", cleaner.unclaimedIDs[0])
	}
	if len(cleaner.removedIDs) != 0 {
		t.Errorf("expected no RemoveCompleted on simulate, got %v", cleaner.removedIDs)
	}
}

func TestDeletionService_ActualDelete_RemovesApprovalEntry(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	returner := &mockApprovalReturner{}
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, deletionQueueDelaySeconds: 1},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      returner,
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{},
		Clients:       &mockClientResolver{},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	// Queue a job WITH ApprovalEntryID and actual deletion enabled
	job := deleteJob{
		Client:          &mockIntegration{deleteErr: nil},
		Item:            integrations.MediaItem{Title: "Firefly", ExternalID: "Firefly", Type: "show", SizeBytes: 1024 * 1024 * 200},
		ApprovalEntryID: 42,
	}
	if err := svc.enqueue(job); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	drainBatchEvent(t, ch)

	// ReturnToPending should NOT be called for actual deletions
	if len(returner.returnedIDs) != 0 {
		t.Errorf("expected 0 ReturnToPending calls for actual deletion, got %d", len(returner.returnedIDs))
	}

	// RemoveEntry SHOULD be called to clean up the orphaned "approved" row
	if len(returner.removedIDs) != 1 {
		t.Fatalf("expected 1 RemoveEntry call, got %d", len(returner.removedIDs))
	}
	if returner.removedIDs[0] != 42 {
		t.Errorf("expected RemoveEntry(42), got RemoveEntry(%d)", returner.removedIDs[0])
	}
}

func TestDeletionService_DryRunLoop_ApproveAndReturn(t *testing.T) {
	// Integration test: simulates the full approve → dry-delete → return to pending loop
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	approvalSvc := approval.NewApprovalService(database, bus)

	deletionSvc := newTestDeletionService(bus, auditLog)
	deletionSvc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: false, deletionQueueDelaySeconds: 1},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      approvalSvc,
		Snoozer:       approvalSvc,
		DiskGroups:    &mockDiskGroupModeReader{},
		Clients:       &mockClientResolver{},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	deletionSvc.Start()
	defer deletionSvc.Stop()

	// 1. Create a pending approval queue item
	intID := seedIntegration(t, database)
	item := seedPendingItem(t, database, intID)

	// 2. Approve it (marks as approved)
	approved, err := approvalSvc.Approve(item.ID)
	if err != nil {
		t.Fatalf("Approve returned error: %v", err)
	}
	if approved.Status != db.StatusApproved {
		t.Fatalf("expected status %q after approve, got %q", db.StatusApproved, approved.Status)
	}

	// 3. Queue deletion with ApprovalEntryID set (simulates what ExecuteApproval does)
	deletionSvc.SignalBatchSize(1)
	if queueErr := deletionSvc.enqueue(deleteJob{
		Client:          nil,
		Item:            integrations.MediaItem{Title: "Firefly", ExternalID: "Firefly", Type: "show", SizeBytes: 5069636198},
		Score:           0.85,
		ForceDryRun:     true,
		ApprovalEntryID: item.ID,
	}); queueErr != nil {
		t.Fatalf("enqueue returned error: %v", queueErr)
	}

	// 4. Wait for batch completion (dry-delete + return to pending)
	drainBatchEvent(t, ch)

	// 5. Verify the approval queue item is back to pending
	var reloaded db.ApprovalQueueItem
	if err := database.First(&reloaded, item.ID).Error; err != nil {
		t.Fatalf("Failed to reload approval queue item: %v", err)
	}
	if reloaded.Status != db.StatusPending {
		t.Errorf("expected status %q after dry-delete return, got %q", db.StatusPending, reloaded.Status)
	}

	// 6. Verify the item can be approved again (the intentional loop)
	approved2, err := approvalSvc.Approve(item.ID)
	if err != nil {
		t.Fatalf("Second Approve returned error: %v", err)
	}
	if approved2.Status != db.StatusApproved {
		t.Errorf("expected status %q after second approve, got %q", db.StatusApproved, approved2.Status)
	}
}

// ---------------------------------------------------------------------------
// Mode-change safety tests
// ---------------------------------------------------------------------------

// TestProcessJob_ModeChangeCancelsJob verifies that a job enqueued in auto mode
// is cancelled (not executed) when the execution mode changes to approval before
// the job is processed.
func TestProcessJob_ModeChangeCancelsJob(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)

	// Start with auto mode, then switch to approval before processing
	settings := &mockSettingsReader{
		deletionsEnabled:          true,
		executionMode:             db.ModeApproval, // mode has already changed
		deletionQueueDelaySeconds: 1,
	}
	svc.SetDependencies(DeletionDeps{Protection: noProtection{}, Settings: settings, Engine: &mockEngineStatsWriter{}, Metrics: &mockDeletionStatsWriter{}, Approval: &mockApprovalReturner{}, Snoozer: &mockApprovalSnoozer{}, DiskGroups: &mockDiskGroupModeReader{}, Clients: &mockClientResolver{}, SunsetCleaner: &mockSunsetQueueCleaner{}})

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	// Enqueue a job that was created when mode was "auto"
	if err := svc.enqueue(deleteJob{
		Client: &mockIntegration{},
		Item: integrations.MediaItem{
			Title:      "Serenity",
			ExternalID: "Serenity",
			Type:       "movie",
			SizeBytes:  1024 * 1024 * 100,
		},
		EnqueuedMode: db.ModeAuto, // was enqueued in auto mode
	}); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	// Wait for the batch to complete
	bce := drainBatchEvent(t, ch)

	// The job should have been cancelled (not deleted or dry-deleted)
	if bce.Succeeded != 1 {
		t.Errorf("expected Succeeded=1 (cancelled counts as succeeded), got %d", bce.Succeeded)
	}

	// Verify audit log has a cancelled entry (mode-change cancellations use
	// ActionCancelled to stay within the SQLite CHECK constraint; the structured
	// log message distinguishes them from user cancellations).
	var entries []db.AuditLogEntry
	database.Find(&entries)
	found := false
	for _, e := range entries {
		if e.Action == db.ActionCancelled && e.MediaName == "Serenity" {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected audit log entry with action 'cancelled' for Serenity")
	}
}

// TestProcessJob_SameModeNotCancelled verifies that a job enqueued in auto mode
// is NOT cancelled when the execution mode is still auto at processing time.
func TestProcessJob_SameModeNotCancelled(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)

	settings := &mockSettingsReader{
		deletionsEnabled:          true,
		executionMode:             db.ModeAuto,
		deletionQueueDelaySeconds: 1,
	}
	svc.SetDependencies(DeletionDeps{Protection: noProtection{}, Settings: settings, Engine: &mockEngineStatsWriter{}, Metrics: &mockDeletionStatsWriter{}, Approval: &mockApprovalReturner{}, Snoozer: &mockApprovalSnoozer{}, DiskGroups: &mockDiskGroupModeReader{}, Clients: &mockClientResolver{}, SunsetCleaner: &mockSunsetQueueCleaner{}})

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	if err := svc.enqueue(deleteJob{
		Client: &mockIntegration{},
		Item: integrations.MediaItem{
			Title:      "Serenity",
			ExternalID: "Serenity",
			Type:       "movie",
			SizeBytes:  1024 * 1024 * 100,
		},
		EnqueuedMode: db.ModeAuto,
	}); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	bce := drainBatchEvent(t, ch)
	if bce.Succeeded != 1 {
		t.Errorf("expected Succeeded=1, got %d", bce.Succeeded)
	}

	// Verify audit log has a "deleted" entry (not cancelled)
	var entries []db.AuditLogEntry
	database.Find(&entries)
	found := false
	for _, e := range entries {
		if e.Action == db.ActionDeleted && e.MediaName == "Serenity" {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected audit log entry with action 'deleted' for Serenity")
	}
}

// TestProcessJob_EmptyEnqueuedModeSkipsCheck verifies that jobs without
// EnqueuedMode set (backward compatibility) are not cancelled by the
// mode-change guard.
func TestProcessJob_EmptyEnqueuedModeSkipsCheck(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)

	settings := &mockSettingsReader{
		deletionsEnabled:          false, // dry-run via DeletionsEnabled
		executionMode:             db.ModeApproval,
		deletionQueueDelaySeconds: 1,
	}
	svc.SetDependencies(DeletionDeps{Protection: noProtection{}, Settings: settings, Engine: &mockEngineStatsWriter{}, Metrics: &mockDeletionStatsWriter{}, Approval: &mockApprovalReturner{}, Snoozer: &mockApprovalSnoozer{}, DiskGroups: &mockDiskGroupModeReader{}, Clients: &mockClientResolver{}, SunsetCleaner: &mockSunsetQueueCleaner{}})

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	// Enqueue with empty EnqueuedMode (simulates pre-upgrade job)
	if err := svc.enqueue(deleteJob{
		Client: &mockIntegration{},
		Item: integrations.MediaItem{
			Title:      "Firefly",
			ExternalID: "Firefly",
			Type:       "show",
			SizeBytes:  1024 * 1024 * 500,
		},
		EnqueuedMode: "", // empty — backward compat
	}); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	bce := drainBatchEvent(t, ch)
	if bce.Succeeded != 1 {
		t.Errorf("expected Succeeded=1, got %d", bce.Succeeded)
	}

	// Should be dry-deleted (not cancelled), because DeletionsEnabled=false
	var entries []db.AuditLogEntry
	database.Find(&entries)
	found := false
	for _, e := range entries {
		if e.Action == db.ActionDryDelete && e.MediaName == "Firefly" {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected audit log entry with action 'dry_delete' for Firefly (backward compat)")
	}
}

// TestProcessJob_AutoToDryRunCancelsJob verifies that a job enqueued in auto mode
// is cancelled when the execution mode changes to dry-run (the other critical
// dangerous transition besides auto→approval).
func TestProcessJob_AutoToDryRunCancelsJob(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)

	settings := &mockSettingsReader{
		deletionsEnabled:          true,
		executionMode:             db.ModeDryRun, // mode changed to dry-run
		deletionQueueDelaySeconds: 1,
	}
	svc.SetDependencies(DeletionDeps{Protection: noProtection{}, Settings: settings, Engine: &mockEngineStatsWriter{}, Metrics: &mockDeletionStatsWriter{}, Approval: &mockApprovalReturner{}, Snoozer: &mockApprovalSnoozer{}, DiskGroups: &mockDiskGroupModeReader{}, Clients: &mockClientResolver{}, SunsetCleaner: &mockSunsetQueueCleaner{}})

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	if err := svc.enqueue(deleteJob{
		Client: &mockIntegration{},
		Item: integrations.MediaItem{
			Title:      "Serenity",
			ExternalID: "Serenity",
			Type:       "movie",
			SizeBytes:  1024 * 1024 * 100,
		},
		EnqueuedMode: db.ModeAuto, // was enqueued in auto mode
	}); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	bce := drainBatchEvent(t, ch)
	if bce.Succeeded != 1 {
		t.Errorf("expected Succeeded=1 (cancelled), got %d", bce.Succeeded)
	}

	// Verify audit log has a cancelled entry (not deleted)
	var entries []db.AuditLogEntry
	database.Find(&entries)
	foundCancelled := false
	foundDeleted := false
	for _, e := range entries {
		if e.MediaName == "Serenity" {
			if e.Action == db.ActionCancelled {
				foundCancelled = true
			}
			if e.Action == db.ActionDeleted {
				foundDeleted = true
			}
		}
	}
	if !foundCancelled {
		t.Error("expected audit log entry with action 'cancelled' for Serenity")
	}
	if foundDeleted {
		t.Error("item should NOT have been deleted — mode changed to dry-run")
	}
}

// TestProcessJob_DryRunToAutoCancelsJob verifies that a job enqueued in dry-run
// mode is cancelled when the execution mode changes to auto. Even though
// ForceDryRun=true would prevent actual deletion, the queue should still be
// cleared for consistency.
func TestProcessJob_DryRunToAutoCancelsJob(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)

	settings := &mockSettingsReader{
		deletionsEnabled:          true,
		executionMode:             db.ModeAuto, // mode changed to auto
		deletionQueueDelaySeconds: 1,
	}
	svc.SetDependencies(DeletionDeps{Protection: noProtection{}, Settings: settings, Engine: &mockEngineStatsWriter{}, Metrics: &mockDeletionStatsWriter{}, Approval: &mockApprovalReturner{}, Snoozer: &mockApprovalSnoozer{}, DiskGroups: &mockDiskGroupModeReader{}, Clients: &mockClientResolver{}, SunsetCleaner: &mockSunsetQueueCleaner{}})

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	if err := svc.enqueue(deleteJob{
		Client: nil, // dry-run jobs have nil client
		Item: integrations.MediaItem{
			Title:      "Firefly",
			ExternalID: "Firefly",
			Type:       "show",
			SizeBytes:  1024 * 1024 * 500,
		},
		ForceDryRun:  true,
		EnqueuedMode: db.ModeDryRun, // was enqueued in dry-run mode
	}); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	bce := drainBatchEvent(t, ch)
	if bce.Succeeded != 1 {
		t.Errorf("expected Succeeded=1 (cancelled), got %d", bce.Succeeded)
	}

	// Verify audit log has a cancelled entry (not dry_delete)
	var entries []db.AuditLogEntry
	database.Find(&entries)
	found := false
	for _, e := range entries {
		if e.Action == db.ActionCancelled && e.MediaName == "Firefly" {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected audit log entry with action 'cancelled' for Firefly")
	}
}

// TestDrainAll_MultiplItemsModeChangeCancelsRemaining verifies that when
// multiple items are in the queue and the mode changes mid-drain, the
// drainAll() early-exit path cancels all remaining items without waiting
// for the rate limiter on each one.
func TestDrainAll_MultiplItemsModeChangeCancelsRemaining(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)

	settings := &mockSettingsReader{
		deletionsEnabled:          true,
		executionMode:             db.ModeApproval, // mode changed from auto to approval
		deletionQueueDelaySeconds: 1,
	}
	svc.SetDependencies(DeletionDeps{Protection: noProtection{}, Settings: settings, Engine: &mockEngineStatsWriter{}, Metrics: &mockDeletionStatsWriter{}, Approval: &mockApprovalReturner{}, Snoozer: &mockApprovalSnoozer{}, DiskGroups: &mockDiskGroupModeReader{}, Clients: &mockClientResolver{}, SunsetCleaner: &mockSunsetQueueCleaner{}})

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	svc.Start()
	defer svc.Stop()

	// Queue 5 items that were enqueued in auto mode
	svc.SignalBatchSize(5)
	for i := 0; i < 5; i++ {
		if err := svc.enqueue(deleteJob{
			Client: &mockIntegration{},
			Item: integrations.MediaItem{
				Title:      fmt.Sprintf("Serenity-%d", i),
				ExternalID: fmt.Sprintf("Serenity-%d", i),
				Type:       "movie",
				SizeBytes:  1024 * 1024 * 100,
			},
			EnqueuedMode: db.ModeAuto,
		}); err != nil {
			t.Fatalf("enqueue returned error: %v", err)
		}
	}

	bce := drainBatchEvent(t, ch)

	// All 5 should be cancelled (succeeded in batch terms)
	if bce.Succeeded != 5 {
		t.Errorf("expected Succeeded=5 (all cancelled), got %d", bce.Succeeded)
	}
	if bce.Failed != 0 {
		t.Errorf("expected Failed=0, got %d", bce.Failed)
	}

	// Verify all 5 audit entries are cancelled
	var entries []db.AuditLogEntry
	database.Where("action = ?", db.ActionCancelled).Find(&entries)
	if len(entries) != 5 {
		t.Errorf("expected 5 cancelled audit entries, got %d", len(entries))
	}

	// Verify no items were actually deleted
	var deletedEntries []db.AuditLogEntry
	database.Where("action = ?", db.ActionDeleted).Find(&deletedEntries)
	if len(deletedEntries) != 0 {
		t.Errorf("expected 0 deleted audit entries, got %d", len(deletedEntries))
	}
}

// TestProcessJob_ModeChangeCancelsJob_PublishesCancelledEvent verifies that
// the DeletionCancelledEvent is published when a job is cancelled due to
// a mode change.
func TestProcessJob_ModeChangeCancelsJob_PublishesCancelledEvent(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)

	settings := &mockSettingsReader{
		deletionsEnabled:          true,
		executionMode:             db.ModeApproval, // mode changed
		deletionQueueDelaySeconds: 1,
	}
	svc.SetDependencies(DeletionDeps{Protection: noProtection{}, Settings: settings, Engine: &mockEngineStatsWriter{}, Metrics: &mockDeletionStatsWriter{}, Approval: &mockApprovalReturner{}, Snoozer: &mockApprovalSnoozer{}, DiskGroups: &mockDiskGroupModeReader{}, Clients: &mockClientResolver{}, SunsetCleaner: &mockSunsetQueueCleaner{}})

	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	svc.Start()
	defer svc.Stop()

	svc.SignalBatchSize(1)

	if err := svc.enqueue(deleteJob{
		Client: &mockIntegration{},
		Item: integrations.MediaItem{
			Title:      "Serenity",
			ExternalID: "Serenity",
			Type:       "movie",
			SizeBytes:  1024 * 1024 * 100,
		},
		EnqueuedMode: db.ModeAuto,
	}); err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	// Drain events looking for DeletionCancelledEvent
	deadline := time.After(testEventTimeout)
	foundCancelled := false
	for !foundCancelled {
		select {
		case evt := <-ch:
			if ce, ok := evt.(events.DeletionCancelledEvent); ok {
				foundCancelled = true
				if ce.MediaName != "Serenity" {
					t.Errorf("expected MediaName 'Serenity', got %q", ce.MediaName)
				}
				if ce.MediaType != "movie" {
					t.Errorf("expected MediaType 'movie', got %q", ce.MediaType)
				}
			}
			// Also check for batch complete to know when to stop
			if _, ok := evt.(events.DeletionBatchCompleteEvent); ok && !foundCancelled {
				t.Fatal("batch completed without DeletionCancelledEvent")
			}
		case <-deadline:
			t.Fatal("timeout waiting for DeletionCancelledEvent")
		}
	}
}

func TestDeletionService_SnoozeDeletionItem(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	settings := &mockSettingsReader{
		deletionsEnabled:    true,
		snoozeDurationHours: 48,
	}
	snoozer := &mockApprovalSnoozer{}
	svc.SetDependencies(DeletionDeps{Protection: noProtection{}, Settings: settings, Engine: &mockEngineStatsWriter{}, Metrics: &mockDeletionStatsWriter{}, Approval: &mockApprovalReturner{}, Snoozer: snoozer, DiskGroups: &mockDiskGroupModeReader{}, Clients: &mockClientResolver{}, SunsetCleaner: &mockSunsetQueueCleaner{}})

	// Queue an item first so SnoozeDeletionItem can find it
	dgID := uint(7)
	err := svc.enqueue(deleteJob{
		Item: integrations.MediaItem{
			Title:         "Firefly",
			ExternalID:    "Firefly",
			Type:          integrations.MediaTypeShow,
			IntegrationID: 42,
		},
		DiskGroupID: &dgID,
	})
	if err != nil {
		t.Fatalf("enqueue returned error: %v", err)
	}

	// Snooze it
	snoozedUntil, err := svc.SnoozeDeletionItem(&dgID, 42, "Firefly")
	if err != nil {
		t.Fatalf("SnoozeDeletionItem returned error: %v", err)
	}

	if snoozedUntil == nil {
		t.Fatal("expected non-nil snoozedUntil")
	}

	// Verify the snoozer was called with correct args
	if snoozer.calledName != "Firefly" {
		t.Errorf("expected snoozer called with name 'Firefly', got %q", snoozer.calledName)
	}
	if snoozer.calledType != "show" {
		t.Errorf("expected snoozer called with type 'show', got %q", snoozer.calledType)
	}
	if snoozer.calledIntegrationID != 42 {
		t.Errorf("expected snoozer called with integrationID 42, got %d", snoozer.calledIntegrationID)
	}
	if snoozer.calledExternalID != "Firefly" {
		t.Errorf("expected snoozer called with externalID 'Firefly', got %q", snoozer.calledExternalID)
	}
	if snoozer.calledDuration != 48 {
		t.Errorf("expected snoozer called with duration 48, got %d", snoozer.calledDuration)
	}
	if snoozer.calledDiskGroupID == nil || *snoozer.calledDiskGroupID != 7 {
		t.Errorf("expected snoozer called with diskGroupID 7, got %v", snoozer.calledDiskGroupID)
	}

	// Verify the item was marked as cancelled (CancelDeletion marks items
	// in the cancellation skip-list; they are physically removed during processing)
	if !svc.IsCancelled(&dgID, 42, "Firefly") {
		t.Error("expected item to be marked as cancelled after snooze")
	}
}

func TestDeletionService_SnoozeDeletionItem_NotInQueue(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	settings := &mockSettingsReader{
		deletionsEnabled:    true,
		snoozeDurationHours: 24,
	}
	snoozer := &mockApprovalSnoozer{}
	svc.SetDependencies(DeletionDeps{Protection: noProtection{}, Settings: settings, Engine: &mockEngineStatsWriter{}, Metrics: &mockDeletionStatsWriter{}, Approval: &mockApprovalReturner{}, Snoozer: snoozer, DiskGroups: &mockDiskGroupModeReader{}, Clients: &mockClientResolver{}, SunsetCleaner: &mockSunsetQueueCleaner{}})

	snoozedUntil, err := svc.SnoozeDeletionItem(nil, 42, "Serenity")
	if !errors.Is(err, ErrDeletionNotQueued) {
		t.Fatalf("SnoozeDeletionItem error = %v, want ErrDeletionNotQueued", err)
	}
	if snoozedUntil != nil {
		t.Errorf("expected nil snoozedUntil, got %v", snoozedUntil)
	}
	if snoozer.calledName != "" {
		t.Errorf("snoozed entry created for %q, which is not queued", snoozer.calledName)
	}
}

// ---------------------------------------------------------------------------
// Score-based processing order tests
// ---------------------------------------------------------------------------

// TestDeletionService_DrainAll_SortsByScoreDescending verifies that drainAll()
// sorts queued items by score descending before processing, regardless of the
// order they were enqueued. This is the centralised fix: DeletionService owns
// deletion ordering, not the callers.
func TestDeletionService_DrainAll_SortsByScoreDescending(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	auditLog := NewAuditLogService(database)
	svc := newTestDeletionService(bus, auditLog)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, deletionQueueDelaySeconds: 1},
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

	// Enqueue 4 items in WRONG order (ascending score — lowest first).
	// drainAll() must re-sort them so highest score is processed first.
	items := []struct {
		title string
		score float64
	}{
		{"Firefly", 0.45},       // lowest — should be deleted last
		{"Serenity", 0.72},      // middle
		{"Serenity 2", 0.91},    // high
		{"Firefly Movie", 1.35}, // highest — should be deleted first
	}

	svc.SignalBatchSize(len(items))
	for _, item := range items {
		if err := svc.enqueue(deleteJob{
			Client: &mockIntegration{deleteErr: nil},
			Item: integrations.MediaItem{
				Title:      item.title,
				ExternalID: item.title,
				Type:       "movie",
				SizeBytes:  1024 * 1024 * 100,
			},
			Score: item.score,
		}); err != nil {
			t.Fatalf("enqueue returned error: %v", err)
		}
	}

	// Start only once everything is queued, or a drain could see a partial queue.
	svc.Start()
	defer svc.Stop()

	// Wait for all items to be processed
	drainBatchEvent(t, ch)

	// Verify audit log entries were created in score-descending order
	// (created_at ASC = processing order since each takes ~3s)
	var entries []db.AuditLogEntry
	if err := database.Where("action = ?", db.ActionDeleted).Order("created_at ASC").Find(&entries).Error; err != nil {
		t.Fatalf("failed to query audit log: %v", err)
	}

	if len(entries) != 4 {
		t.Fatalf("expected 4 audit entries, got %d", len(entries))
	}

	// First processed should be highest score (1.35)
	if entries[0].MediaName != "Firefly Movie" {
		t.Errorf("expected first deletion to be 'Firefly Movie' (score 1.35), got %q (score %.2f)",
			entries[0].MediaName, entries[0].Score)
	}
	// Second should be 0.91
	if entries[1].MediaName != "Serenity 2" {
		t.Errorf("expected second deletion to be 'Serenity 2' (score 0.91), got %q (score %.2f)",
			entries[1].MediaName, entries[1].Score)
	}
	// Third should be 0.72
	if entries[2].MediaName != "Serenity" {
		t.Errorf("expected third deletion to be 'Serenity' (score 0.72), got %q (score %.2f)",
			entries[2].MediaName, entries[2].Score)
	}
	// Last should be lowest score (0.45)
	if entries[3].MediaName != "Firefly" {
		t.Errorf("expected last deletion to be 'Firefly' (score 0.45), got %q (score %.2f)",
			entries[3].MediaName, entries[3].Score)
	}

	// Also verify scores are monotonically descending in processing order
	for i := 1; i < len(entries); i++ {
		if entries[i].Score > entries[i-1].Score {
			t.Errorf("processing order violated: entry %d (score %.4f) > entry %d (score %.4f)",
				i, entries[i].Score, i-1, entries[i-1].Score)
		}
	}
}

type mockDeletionAuditor struct {
	createIntentErr error
	markDeletedErr  error
	nextID          uint
	intents         []db.AuditLogEntry
	markCalls       int
}

func (m *mockDeletionAuditor) Create(_ db.AuditLogEntry) error { return nil }

func (m *mockDeletionAuditor) LogSent(entry db.AuditLogEntry) (uint, error) {
	if m.createIntentErr != nil {
		return 0, m.createIntentErr
	}
	m.nextID++
	entry.ID = m.nextID
	entry.Action = db.ActionPendingDelete
	m.intents = append(m.intents, entry)
	return entry.ID, nil
}

func (m *mockDeletionAuditor) LogDeleted(_ uint) error {
	m.markCalls++
	return m.markDeletedErr
}

func (m *mockDeletionAuditor) LogFailed(uint) error { return nil }

func TestExecuteDeletion_AbortsWhenIntentWriteFails(t *testing.T) {
	bus := newTestBus(t)
	svc := newTestDeletionService(bus, NewAuditLogService(setupTestDB(t)))
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeAuto},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{mode: db.ModeAuto},
		Clients:       &mockClientResolver{deleter: &mockIntegration{}},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})
	client := &mockIntegration{}
	svc.auditLog = &mockDeletionAuditor{createIntentErr: errors.New("audit db locked")}

	svc.executeDeletion(deleteJob{
		Client: client,
		Item:   integrations.MediaItem{Title: "Serenity", ExternalID: "Serenity", Type: "movie", SizeBytes: 100},
	}, nil)

	if client.deleteCalls != 0 {
		t.Errorf("expected no live delete when intent write fails, got %d calls", client.deleteCalls)
	}
}

func TestExecuteDeletion_KeepsIntentWhenMarkDeletedFails(t *testing.T) {
	bus := newTestBus(t)
	svc := newTestDeletionService(bus, NewAuditLogService(setupTestDB(t)))
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeAuto},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{mode: db.ModeAuto},
		Clients:       &mockClientResolver{deleter: &mockIntegration{}},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})
	client := &mockIntegration{}
	auditor := &mockDeletionAuditor{markDeletedErr: errors.New("disk full")}
	svc.auditLog = auditor

	svc.executeDeletion(deleteJob{
		Client: client,
		Item:   integrations.MediaItem{Title: "Serenity", ExternalID: "Serenity", Type: "movie", SizeBytes: 100},
	}, nil)

	if client.deleteCalls != 1 {
		t.Errorf("expected live delete to proceed, got %d calls", client.deleteCalls)
	}
	if len(auditor.intents) != 1 || auditor.intents[0].Action != db.ActionPendingDelete {
		t.Errorf("expected pending_delete intent row, got %+v", auditor.intents)
	}
	if auditor.markCalls != 1 {
		t.Errorf("expected LogDeleted to be attempted once, got %d", auditor.markCalls)
	}
	if svc.auditPostDeleteFailures.Load() != 1 {
		t.Errorf("expected auditPostDeleteFailures=1, got %d", svc.auditPostDeleteFailures.Load())
	}
}

func TestExecuteDeletion_LogsFailure(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	audit := NewAuditLogService(database)
	svc := newTestDeletionService(bus, audit)
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeAuto},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{mode: db.ModeAuto},
		Clients:       &mockClientResolver{deleter: &mockIntegration{}},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})
	client := &mockIntegration{deleteErr: errors.New("radarr 500")}

	svc.executeDeletion(deleteJob{
		Client: client,
		Item:   integrations.MediaItem{Title: "Serenity", ExternalID: "Serenity", Type: "movie", SizeBytes: 100},
	}, nil)

	if client.deleteCalls != 1 {
		t.Errorf("expected live delete to be attempted, got %d calls", client.deleteCalls)
	}

	var entries []db.AuditLogEntry
	if err := database.Order("id").Find(&entries).Error; err != nil {
		t.Fatalf("failed to query the audit log: %v", err)
	}
	if len(entries) != 2 || entries[0].Action != db.ActionPendingDelete || entries[1].Action != db.ActionFailed || entries[1].MediaName != "Serenity" {
		t.Errorf("audit log = %+v, want one sent and one failed entry", entries)
	}
	if svc.Failed() != 1 {
		t.Errorf("expected failed=1, got %d", svc.Failed())
	}
	if svc.AuditFailIntentFailures() != 0 {
		t.Errorf("expected LogFailed to succeed, got auditFailIntentFailures=%d", svc.AuditFailIntentFailures())
	}
}

// Jobs are deduplicated and cancelled by (disk group, integration, external ID).
// Every job here has the same title and type.
func TestEnqueue_DedupByHoldIdentity(t *testing.T) {
	database := setupTestDB(t)
	svc := newTestDeletionService(newTestBus(t), NewAuditLogService(database))
	client := &recordingIntegration{}
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{mode: db.ModeAuto},
		Clients:       &mockClientResolver{deleter: client},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})
	group1, group2 := uint(1), uint(2)
	for _, id := range []uint{group1, group2} { // audit entries refer to them
		if err := database.Create(&db.DiskGroup{ID: id, MountPath: fmt.Sprintf("/mnt/%d", id)}).Error; err != nil {
			t.Fatalf("create disk group: %v", err)
		}
	}

	job := func(group *uint, integrationID uint, externalID string) deleteJob {
		return deleteJob{Client: client, DiskGroupID: group, Item: integrations.MediaItem{
			Title: "Firefly", Type: "show", SizeBytes: 1, IntegrationID: integrationID, ExternalID: externalID,
		}}
	}
	for _, j := range []deleteJob{
		job(&group1, 1, "1"),
		job(&group1, 1, "1"), // the only duplicate
		job(&group1, 1, "2"),
		job(&group1, 2, "1"),
		job(&group2, 1, "1"),
	} {
		if err := svc.enqueue(j); err != nil {
			t.Fatalf("enqueue: %v", err)
		}
	}
	if svc.QueueLen() != 4 {
		t.Fatalf("queued %d jobs, want 4", svc.QueueLen())
	}

	if !svc.CancelDeletion(&group1, 1, "1") {
		t.Fatal("expected the queued job to be cancelled")
	}
	if svc.CancelDeletion(nil, 1, "1") {
		t.Error("cancelled a job without naming its disk group")
	}
	for {
		j, ok := svc.dequeueJob()
		if !ok {
			break
		}
		svc.processJob(j)
	}
	if got := len(client.titles()); got != 3 {
		t.Errorf("deleted %d items, want the 3 that were not cancelled", got)
	}
}

// panickingIntegration panics for one title and deletes everything else.
type panickingIntegration struct {
	mockIntegration
	panicOn string
}

func (p *panickingIntegration) DeleteMediaItem(item integrations.MediaItem, opts integrations.DeleteOptions) error {
	if item.Title == p.panicOn {
		panic("boom")
	}
	return p.mockIntegration.DeleteMediaItem(item, opts)
}

// panickingModeReader panics on its first lookup, which happens in drainAll
// before processJob takes over.
type panickingModeReader struct {
	mockDiskGroupModeReader
	calls int
}

func (p *panickingModeReader) GetByID(id uint) (*db.DiskGroup, error) {
	p.calls++
	if p.calls == 1 {
		panic("boom")
	}
	return p.mockDiskGroupModeReader.GetByID(id)
}

func TestDeletionService_WorkerSurvivesPanic(t *testing.T) {
	groupID := uint(1)
	tests := []struct {
		name       string
		panicOn    string
		modes      DiskGroupResolver
		job        deleteJob
		wantFailed int64
	}{
		{"in job", "Serenity", &mockDiskGroupModeReader{}, deleteJob{}, 1},
		{"outside job", "", &panickingModeReader{}, deleteJob{EnqueuedMode: db.ModeAuto, DiskGroupID: &groupID}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bus := newTestBus(t)
			svc := newTestDeletionService(bus, NewAuditLogService(setupTestDB(t)))
			svc.SetDependencies(DeletionDeps{
				Protection:    noProtection{},
				Settings:      &mockSettingsReader{deletionsEnabled: true},
				Engine:        &mockEngineStatsWriter{},
				Metrics:       &mockDeletionStatsWriter{},
				Approval:      &mockApprovalReturner{},
				Snoozer:       &mockApprovalSnoozer{},
				DiskGroups:    tt.modes,
				Clients:       &mockClientResolver{},
				SunsetCleaner: &mockSunsetQueueCleaner{},
			})
			// Queue both jobs before the worker starts so one drain sees both.
			client := &panickingIntegration{panicOn: tt.panicOn}
			first := tt.job
			first.Client, first.Score = client, 1
			first.Item = integrations.MediaItem{Title: "Serenity", ExternalID: "Serenity", Type: "movie", SizeBytes: 100}
			second := deleteJob{Client: client, Item: integrations.MediaItem{Title: "Firefly", ExternalID: "Firefly", Type: "show", SizeBytes: 100}}
			for _, job := range []deleteJob{first, second} {
				if err := svc.enqueue(job); err != nil {
					t.Fatalf("enqueue returned error: %v", err)
				}
			}
			svc.Start()
			defer svc.Stop()

			deadline := time.Now().Add(testEventTimeout)
			for svc.Processed() < 1 {
				if time.Now().After(deadline) {
					t.Fatal("worker did not process the next job after a panic")
				}
				time.Sleep(time.Millisecond)
			}
			if got := svc.Failed(); got != tt.wantFailed {
				t.Errorf("Failed() = %d, want %d", got, tt.wantFailed)
			}
		})
	}
}

// recordingIntegration records the titles it is asked to delete.
type recordingIntegration struct {
	mockIntegration
	mu      sync.Mutex
	deleted []string
}

func (r *recordingIntegration) DeleteMediaItem(item integrations.MediaItem, _ integrations.DeleteOptions) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deleted = append(r.deleted, item.Title)
	return nil
}

func (r *recordingIntegration) titles() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.deleted)
}

// observingIntegration calls observe while it deletes an item.
type observingIntegration struct {
	mockIntegration
	observe func()
}

func (o *observingIntegration) DeleteMediaItem(integrations.MediaItem, integrations.DeleteOptions) error {
	o.observe()
	return nil
}

func TestDeletionService_IsDeleting(t *testing.T) {
	svc, _ := newSunsetHoldService(t)
	check := func(when, title string, deleting bool) {
		t.Helper()
		if got := svc.CurrentlyDeleting(); got != title {
			t.Errorf("%s: CurrentlyDeleting() = %q, want %q", when, got, title)
		}
		if got := svc.IsDeleting(1, "7"); got != deleting {
			t.Errorf("%s: IsDeleting(1, 7) = %t, want %t", when, got, deleting)
		}
		// Other items can have the same title
		if svc.IsDeleting(2, "7") || svc.IsDeleting(1, "8") {
			t.Errorf("%s: another item counts as being deleted", when)
		}
	}
	observed := false
	check("before", "", false)
	svc.processJob(sunsetJob(&observingIntegration{observe: func() {
		observed = true
		check("during", "Serenity", true)
	}}))
	check("after", "", false)
	if !observed {
		t.Error("nothing was deleted")
	}
}

// diskGroupModes implements DiskGroupResolver with a mode for each disk group.
type diskGroupModes map[uint]string

func (m diskGroupModes) GetByID(id uint) (*db.DiskGroup, error) {
	return &db.DiskGroup{Mode: m[id]}, nil
}

func (diskGroupModes) PauseForStuckDeletion(db.StuckDeletion) uint { return 0 }
func (diskGroupModes) ListStuckDeletions() []db.StuckDeletion      { return nil }
func (diskGroupModes) EndStuckDeletion(db.StuckDeletion)           {}

func (m diskGroupModes) ResolveForItem(_ uint, _ string) (*db.DiskGroup, error) { return nil, nil }

// Cancelling some jobs must not rush the others past the rate limiter, because
// the pause between deletions is the user's chance to cancel them too.
func TestDeletionService_Drain_CancelledJobsDoNotRushTheRest(t *testing.T) {
	kept, changed := uint(1), uint(2)
	tests := []struct {
		name   string
		group  *uint // of the jobs that get cancelled
		cancel bool
	}{
		{"cancelled by the user", &kept, true},
		{"mode of another disk group changed", &changed, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			database := setupTestDB(t)
			for _, id := range []uint{kept, changed} { // audit entries refer to them
				if err := database.Create(&db.DiskGroup{ID: id, MountPath: fmt.Sprintf("/mnt/%d", id)}).Error; err != nil {
					t.Fatalf("create disk group: %v", err)
				}
			}
			svc := newTestDeletionService(newTestBus(t), NewAuditLogService(database))
			svc.SetDependencies(DeletionDeps{
				Protection:    noProtection{},
				Settings:      &mockSettingsReader{deletionsEnabled: true},
				Engine:        &mockEngineStatsWriter{},
				Metrics:       &mockDeletionStatsWriter{},
				Approval:      &mockApprovalReturner{},
				Snoozer:       &mockApprovalSnoozer{},
				DiskGroups:    diskGroupModes{kept: db.ModeAuto, changed: db.ModeDryRun},
				Clients:       &mockClientResolver{},
				SunsetCleaner: &mockSunsetQueueCleaner{},
			})
			// Only one deletion fits in the test, so any other one skipped the limiter.
			svc.SetTestPace(rate.NewLimiter(rate.Every(time.Hour), 1), 10*time.Millisecond)

			client := &recordingIntegration{}
			for i, job := range []struct {
				title string
				group *uint
			}{
				{"Firefly 1", &kept},
				{"Serenity 1", tt.group},
				{"Serenity 2", tt.group},
				{"Firefly 2", &kept},
				{"Firefly 3", &kept},
			} {
				if err := svc.enqueue(deleteJob{
					Client: client, Score: float64(10 - i), EnqueuedMode: db.ModeAuto, DiskGroupID: job.group,
					Item: integrations.MediaItem{Title: job.title, ExternalID: job.title, Type: integrations.MediaTypeMovie, SizeBytes: 100},
				}); err != nil {
					t.Fatalf("enqueue returned error: %v", err)
				}
			}
			if tt.cancel {
				svc.CancelDeletion(tt.group, 0, "Serenity 1")
				svc.CancelDeletion(tt.group, 0, "Serenity 2")
			}
			svc.Start()

			// One deletion and two cancellations, without waiting for the limiter.
			deadline := time.Now().Add(testEventTimeout)
			for svc.Processed() < 3 {
				if time.Now().After(deadline) {
					t.Fatalf("processed %d jobs, want 3: cancelled jobs must not wait", svc.Processed())
				}
				time.Sleep(time.Millisecond)
			}
			time.Sleep(50 * time.Millisecond) // long enough for the rest to be rushed
			if got := client.titles(); !slices.Equal(got, []string{"Firefly 1"}) {
				t.Errorf("deleted %v, want only Firefly 1 before the next pause ends", got)
			}

			svc.Stop()
			if got := client.titles(); slices.Contains(got, "Firefly 3") {
				t.Errorf("Stop deleted a job that was still queued: %v", got)
			}
			for _, title := range client.titles() {
				if strings.HasPrefix(title, "Serenity") {
					t.Errorf("deleted cancelled job %q", title)
				}
			}
		})
	}
}
