package deletion

import (
	"errors"
	"fmt"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
	"capacitarr/internal/services/approval"
)

// TestApprovalService_ExecuteApproval_UsesPerDiskGroupMode verifies that
// ExecuteApproval resolves the per-disk-group mode (not the global
// DefaultDiskGroupMode) when determining ForceDryRun. This is a regression
// test for a bug where items in an "approval"-mode disk group were dry-deleted
// and returned to pending because the code checked prefs.DefaultDiskGroupMode
// (which defaults to "dry-run") instead of the actual disk group's mode.
func TestApprovalService_ExecuteApproval_UsesPerDiskGroupMode(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)

	// Register integration factories so CreateClient works
	integrations.RegisterAllFactories()

	// Create services
	approvalSvc := approval.NewApprovalService(database, bus)
	auditLogSvc := NewAuditLogService(database)
	deletionSvc := NewDeletionService(bus, auditLogSvc)

	// Wire deletion service dependencies (don't Start() — we just inspect the queue)
	// The DiskGroups mock returns approval mode, and the Clients mock provides a deleter.
	deletionSvc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeDryRun, deletionQueueDelaySeconds: 300},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{mode: db.ModeApproval},
		Clients:       &mockClientResolver{deleter: &mockIntegration{}},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	// Seed integration
	ic := db.IntegrationConfig{
		Type: "sonarr", Name: "Test Sonarr", URL: "http://localhost:8989", APIKey: "key",
	}
	database.Create(&ic)

	// Create a disk group in "approval" mode
	dg := db.DiskGroup{
		MountPath:    "/media",
		TotalBytes:   1000000000,
		UsedBytes:    900000000,
		ThresholdPct: 85,
		TargetPct:    75,
		Mode:         db.ModeApproval, // disk group is in approval mode
	}
	database.Create(&dg)

	// Create a pending approval queue item linked to the approval-mode disk group
	dgID := dg.ID
	item := db.ApprovalQueueItem{
		MediaName:       "Firefly",
		MediaType:       "show",
		SizeBytes:       5000000000,
		Score:           0.85,
		IntegrationID:   ic.ID,
		ExternalID:      "42",
		DiskGroupID:     &dgID,
		CollectionGroup: "Firefly Collection",
		Status:          db.StatusPending,
	}
	database.Create(&item)

	// Enable preferences with DeletionsEnabled=true but DefaultDiskGroupMode="dry-run"
	database.Model(&db.PreferenceSet{}).Where("id = 1").Updates(map[string]any{
		"deletions_enabled":       true,
		"default_disk_group_mode": db.ModeDryRun, // global default is dry-run
	})

	// Execute the approval
	_, err := approvalSvc.ExecuteApproval(item.ID, approval.ExecuteApprovalDeps{
		Deletion: deletionSvc,
	})
	if err != nil {
		t.Fatalf("ExecuteApproval failed: %v", err)
	}

	// Inspect the queued deletion job — ForceDryRun should be false because
	// the item's disk group is in "approval" mode (not "dry-run")
	deletionSvc.queuedMu.Lock()
	defer deletionSvc.queuedMu.Unlock()

	if len(deletionSvc.queuedItems) != 1 {
		t.Fatalf("Expected 1 queued item, got %d", len(deletionSvc.queuedItems))
	}

	job := deletionSvc.queuedItems[0]
	if job.ForceDryRun {
		t.Errorf("ForceDryRun should be false (disk group is in approval mode), but got true — " +
			"this means the code is checking DefaultDiskGroupMode instead of the actual disk group mode")
	}
	if job.EnqueuedMode != db.ModeApproval {
		t.Errorf("Expected EnqueuedMode=%q, got %q", db.ModeApproval, job.EnqueuedMode)
	}
	// DiskGroupID must be propagated so processJob's resolveCurrentMode checks the
	// correct disk group — without it, the fallback to DefaultDiskGroupMode causes
	// false cancellation when the default differs from the item's disk group mode.
	if job.DiskGroupID == nil || *job.DiskGroupID != dg.ID {
		t.Errorf("Expected DiskGroupID=%d, got %v — processJob will use wrong fallback mode", dg.ID, job.DiskGroupID)
	}
	if job.CollectionGroup != "Firefly Collection" {
		t.Errorf("Expected CollectionGroup=%q, got %q", "Firefly Collection", job.CollectionGroup)
	}
}

// TestApprovalService_ExecuteApproval_FallsBackToDefaultMode verifies that
// ExecuteApproval falls back to DefaultDiskGroupMode when the approval item
// never had a DiskGroupID, which only a manual delete can create.
func TestApprovalService_ExecuteApproval_FallsBackToDefaultMode(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)

	integrations.RegisterAllFactories()

	approvalSvc := approval.NewApprovalService(database, bus)
	auditLogSvc := NewAuditLogService(database)
	deletionSvc := NewDeletionService(bus, auditLogSvc)

	// Global default is dry-run, deletions enabled. DiskGroups mock returns error
	// (no group found) so QueueFromApproval falls back to DefaultDiskGroupMode.
	deletionSvc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeDryRun, deletionQueueDelaySeconds: 300},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{},
		Clients:       &mockClientResolver{deleter: &mockIntegration{}},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	// Seed integration
	ic := db.IntegrationConfig{
		Type: "sonarr", Name: "Test Sonarr", URL: "http://localhost:8989", APIKey: "key",
	}
	database.Create(&ic)

	// Create a pending approval queue item WITHOUT a DiskGroupID
	item := db.ApprovalQueueItem{
		MediaName:     "Serenity",
		MediaType:     "movie",
		SizeBytes:     3000000000,
		Score:         0.70,
		IntegrationID: ic.ID,
		ExternalID:    "99",
		DiskGroupID:   nil, // the integration has no disk group
		UserInitiated: true,
		Status:        db.StatusPending,
	}
	database.Create(&item)

	// Execute the approval — should fall back to DefaultDiskGroupMode ("dry-run")
	_, err := approvalSvc.ExecuteApproval(item.ID, approval.ExecuteApprovalDeps{
		Deletion: deletionSvc,
	})
	if err != nil {
		t.Fatalf("ExecuteApproval failed: %v", err)
	}

	// ForceDryRun should be true because the fallback uses DefaultDiskGroupMode="dry-run"
	deletionSvc.queuedMu.Lock()
	defer deletionSvc.queuedMu.Unlock()

	if len(deletionSvc.queuedItems) != 1 {
		t.Fatalf("Expected 1 queued item, got %d", len(deletionSvc.queuedItems))
	}

	job := deletionSvc.queuedItems[0]
	if !job.ForceDryRun {
		t.Errorf("ForceDryRun should be true (no disk group, fallback to dry-run default), but got false")
	}
	if job.EnqueuedMode != db.ModeDryRun {
		t.Errorf("Expected EnqueuedMode=%q, got %q", db.ModeDryRun, job.EnqueuedMode)
	}
}

func TestApprovalService_ExecuteApproval_QueueFullLeavesPending(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	approvalSvc := approval.NewApprovalService(database, bus)
	deletionSvc := NewDeletionService(bus, NewAuditLogService(database))
	deletionSvc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeApproval, deletionQueueDelaySeconds: 300},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{mode: db.ModeApproval},
		Clients:       &mockClientResolver{deleter: &mockIntegration{}},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})

	ic := db.IntegrationConfig{
		Type: "sonarr", Name: "Test Sonarr", URL: "http://localhost:8989", APIKey: "key",
	}
	database.Create(&ic)

	item := db.ApprovalQueueItem{
		MediaName:     "Firefly",
		MediaType:     "show",
		SizeBytes:     1000,
		IntegrationID: ic.ID,
		ExternalID:    "42",
		Status:        db.StatusPending,
		UserInitiated: true, // only a manual delete can have no disk group
	}
	database.Create(&item)

	for i := 0; i < 500; i++ {
		if err := deletionSvc.enqueue(deleteJob{
			Item: integrations.MediaItem{Title: fmt.Sprintf("Filler-%d", i), ExternalID: fmt.Sprintf("Filler-%d", i), Type: "movie"},
		}); err != nil {
			t.Fatalf("failed to fill queue: %v", err)
		}
	}

	_, err := approvalSvc.ExecuteApproval(item.ID, approval.ExecuteApprovalDeps{Deletion: deletionSvc})
	if err == nil {
		t.Fatal("expected queue-full error")
	}
	if !errors.Is(err, ErrDeletionQueueFull) {
		t.Errorf("expected ErrDeletionQueueFull, got %v", err)
	}

	var got db.ApprovalQueueItem
	if dbErr := database.First(&got, item.ID).Error; dbErr != nil {
		t.Fatalf("failed to reload approval: %v", dbErr)
	}
	if got.Status != db.StatusPending {
		t.Errorf("expected status pending after queue-full, got %s", got.Status)
	}
}

// A hold whose disk group is gone must not be deleted under the default mode,
// which is auto here.
func TestApprovalService_ExecuteApproval_RefusesWhenDiskGroupGone(t *testing.T) {
	missing := uint(99)
	for name, hold := range map[string]db.ApprovalQueueItem{
		"engine hold orphaned by the group's deletion": {DiskGroupID: nil},
		"group cannot be loaded":                       {DiskGroupID: &missing, UserInitiated: true},
	} {
		t.Run(name, func(t *testing.T) {
			database := setupTestDB(t)
			bus := newTestBus(t)
			svc := newTestDeletionService(bus, NewAuditLogService(database))
			svc.SetDependencies(DeletionDeps{
				Protection:    noProtection{},
				Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeAuto},
				Engine:        &mockEngineStatsWriter{},
				Metrics:       &mockDeletionStatsWriter{},
				Approval:      &mockApprovalReturner{},
				Snoozer:       &mockApprovalSnoozer{},
				DiskGroups:    &mockDiskGroupModeReader{}, // GetByID fails
				Clients:       &mockClientResolver{deleter: &mockIntegration{}},
				SunsetCleaner: &mockSunsetQueueCleaner{},
			})
			hold.MediaName, hold.MediaType, hold.Status = "Serenity", "movie", db.StatusPending
			hold.IntegrationID, hold.ExternalID = seedIntegration(t, database), "1"
			if hold.DiskGroupID != nil {
				if err := database.Create(&db.DiskGroup{ID: missing, MountPath: "/mnt/media"}).Error; err != nil {
					t.Fatalf("create disk group: %v", err)
				}
			}
			if err := database.Create(&hold).Error; err != nil {
				t.Fatalf("create hold: %v", err)
			}

			_, err := approval.NewApprovalService(database, bus).ExecuteApproval(hold.ID, approval.ExecuteApprovalDeps{Deletion: svc})
			if !errors.Is(err, ErrApprovalDiskGroupGone) {
				t.Errorf("err = %v, want ErrApprovalDiskGroupGone", err)
			}
			if svc.QueueLen() != 0 {
				t.Error("the item was queued for deletion")
			}
			var after db.ApprovalQueueItem
			database.First(&after, hold.ID)
			if after.Status != db.StatusPending {
				t.Errorf("status = %q, want it to stay pending", after.Status)
			}
		})
	}
}
