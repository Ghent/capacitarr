package deletion

import (
	"errors"
	"slices"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
)

const testHoldID = uint(42)

// newSunsetHoldService returns a service that is not started, so tests can run
// single jobs with processJob.
func newSunsetHoldService(t *testing.T) (*DeletionService, *mockSunsetQueueCleaner) {
	t.Helper()
	database := setupTestDB(t)
	seedIntegration(t, database)
	svc := newTestDeletionService(newTestBus(t), NewAuditLogService(database))
	cleaner := &mockSunsetQueueCleaner{}
	svc.SetDependencies(DeletionDeps{
		Protection:    noProtection{},
		Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeSunset},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{mode: db.ModeSunset},
		Clients:       &mockClientResolver{},
		SunsetCleaner: cleaner,
	})
	svc.SetTestPace(rate.NewLimiter(rate.Inf, 1), time.Hour)
	return svc, cleaner
}

func sunsetJob(client integrations.MediaDeleter) deleteJob {
	return deleteJob{
		Client:            client,
		Item:              integrations.MediaItem{Title: "Serenity", ExternalID: "7", IntegrationID: 1, Type: "movie", SizeBytes: 100},
		SunsetQueueItemID: testHoldID,
		EnqueuedMode:      db.ModeSunset,
	}
}

// cancelDuringDelete cancels the item while the *arr call is running.
type cancelDuringDelete struct {
	mockIntegration
	svc *DeletionService
}

func (c *cancelDuringDelete) DeleteMediaItem(item integrations.MediaItem, _ integrations.DeleteOptions) error {
	c.svc.CancelDeletion(nil, item.IntegrationID, item.ExternalID)
	return c.deleteErr
}

// panickingStats panics after the media was deleted.
type panickingStats struct{}

func (panickingStats) IncrementDeletionStats(int64) error { panic("boom") }

func TestSunsetHold_AfterProcessing(t *testing.T) {
	tests := []struct {
		name          string
		setup         func(*DeletionService, *mockSunsetQueueCleaner, *deleteJob)
		wantUnclaimed bool
		wantCancelled bool
		wantRemoved   bool
	}{
		{
			name:        "deleted",
			setup:       func(*DeletionService, *mockSunsetQueueCleaner, *deleteJob) {},
			wantRemoved: true,
		},
		{
			name: "deletion failed",
			setup: func(_ *DeletionService, _ *mockSunsetQueueCleaner, job *deleteJob) {
				job.Client = &mockIntegration{deleteErr: errors.New("offline")}
			},
			wantUnclaimed: true,
		},
		{
			name: "no client",
			setup: func(_ *DeletionService, _ *mockSunsetQueueCleaner, job *deleteJob) {
				job.Client = nil
			},
			wantUnclaimed: true,
		},
		{
			name: "panic before the media was deleted",
			setup: func(_ *DeletionService, _ *mockSunsetQueueCleaner, job *deleteJob) {
				job.Client = &panickingIntegration{panicOn: "Serenity"}
			},
			wantUnclaimed: true,
		},
		{
			name: "panic after the media was deleted",
			setup: func(svc *DeletionService, _ *mockSunsetQueueCleaner, _ *deleteJob) {
				svc.metrics = panickingStats{}
			},
		},
		{
			name: "cancelled during a call that fails",
			setup: func(svc *DeletionService, _ *mockSunsetQueueCleaner, job *deleteJob) {
				job.Client = &cancelDuringDelete{mockIntegration{deleteErr: errors.New("offline")}, svc}
			},
			wantCancelled: true,
		},
		{
			name: "left sunset mode",
			setup: func(svc *DeletionService, _ *mockSunsetQueueCleaner, _ *deleteJob) {
				svc.settings = &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeAuto}
			},
			wantCancelled: true,
		},
		{
			name: "hold cannot be checked",
			setup: func(_ *DeletionService, cleaner *mockSunsetQueueCleaner, _ *deleteJob) {
				cleaner.claimErr = errors.New("database error")
			},
			wantUnclaimed: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, cleaner := newSunsetHoldService(t)
			job := sunsetJob(&mockIntegration{})
			tt.setup(svc, cleaner, &job)

			if err := svc.enqueue(job); err != nil {
				t.Fatalf("enqueue: %v", err)
			}
			job, _ = svc.dequeueJob()
			svc.processJob(job)

			for what, got := range map[string]struct {
				ids  []uint
				want bool
			}{
				"released":  {cleaner.unclaimedIDs, tt.wantUnclaimed},
				"cancelled": {cleaner.cancelledIDs, tt.wantCancelled},
				"completed": {cleaner.removedIDs, tt.wantRemoved},
			} {
				if slices.Contains(got.ids, testHoldID) != got.want {
					t.Errorf("hold %s = %v, want %v", what, !got.want, got.want)
				}
			}
			if svc.IsCancelled(nil, 1, "7") {
				t.Error("cancellation is left over and would cancel the item's next deletion")
			}
		})
	}
}

// The sunset queue can cancel a hold while its job is being handed over.
func TestSunsetHold_RemovedHoldIsNotDeleted(t *testing.T) {
	svc, cleaner := newSunsetHoldService(t)
	cleaner.holdGone = true
	client := &mockIntegration{}
	svc.processJob(sunsetJob(client))
	if client.deleteCalls != 0 {
		t.Error("deleted media whose sunset hold was removed")
	}
}

func TestSunsetHold_QueueCancellation(t *testing.T) {
	tests := []struct {
		name          string
		cancel        func(*DeletionService)
		wantCancelled bool // removed immediately, without waiting for the worker
	}{
		{"cancel", func(s *DeletionService) { s.CancelDeletion(nil, 1, "7") }, true},
		{"snooze", func(s *DeletionService) { _, _ = s.SnoozeDeletionItem(nil, 1, "7") }, true},
		{"clear", func(s *DeletionService) { s.ClearQueue() }, true},
		{"deletions turned off", func(s *DeletionService) { s.ReleaseQueue() }, false},
		{"cancel, then deletions turned off", func(s *DeletionService) {
			s.CancelDeletion(nil, 1, "7")
			s.ReleaseQueue()
		}, true},
	}
	for _, tt := range tests {
		for _, end := range []string{"processed", "shut down first"} {
			t.Run(tt.name+"/"+end, func(t *testing.T) {
				svc, cleaner := newSunsetHoldService(t)
				client := &mockIntegration{}
				if err := svc.enqueue(sunsetJob(client)); err != nil {
					t.Fatalf("enqueue: %v", err)
				}
				tt.cancel(svc)
				if got := len(cleaner.cancelledIDs) > 0; got != tt.wantCancelled {
					t.Errorf("hold removed right away = %v, want %v", got, tt.wantCancelled)
				}

				if end == "processed" {
					svc.drainAll()
				} else {
					svc.releaseQueue()
				}
				if client.deleteCalls != 0 {
					t.Error("deleted a cancelled item")
				}
				if got := len(cleaner.unclaimedIDs) > 0; got == tt.wantCancelled {
					t.Errorf("hold released for retry = %v, want %v", got, !tt.wantCancelled)
				}
			})
		}
	}
}

// A cleared queue used to wait for the next enqueue, blocking its items.
func TestClearQueue_WorkerFinishesCancelledJobs(t *testing.T) {
	svc, _ := newSunsetHoldService(t)
	if err := svc.enqueue(sunsetJob(&mockIntegration{})); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	svc.Start()
	defer svc.Stop()
	svc.ClearQueue()

	deadline := time.Now().Add(testEventTimeout)
	for svc.Processed() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("cleared job was never finished")
		}
		time.Sleep(time.Millisecond)
	}
}

// Treating these handoffs as queued would leave the hold claimed with no job
// that ever settles it.
func TestEnqueue_SunsetHoldBehindUnfinishedJob(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*DeletionService, deleteJob)
		want  error
	}{
		{"same hold still queued", func(*DeletionService, deleteJob) {}, nil},
		{"cancelled job still queued", func(s *DeletionService, _ deleteJob) { s.ReleaseQueue() }, ErrDeletionBusy},
		{"job in flight", func(s *DeletionService, _ deleteJob) { s.dequeueJob() }, ErrDeletionBusy},
		{"job of an older hold", func(s *DeletionService, _ deleteJob) { s.queuedItems[0].SunsetQueueItemID-- }, ErrDeletionBusy},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, _ := newSunsetHoldService(t)
			job := sunsetJob(&mockIntegration{})
			if err := svc.enqueue(job); err != nil {
				t.Fatalf("enqueue: %v", err)
			}
			tt.setup(svc, job)
			if err := svc.enqueue(job); !errors.Is(err, tt.want) {
				t.Errorf("enqueue = %v, want %v", err, tt.want)
			}
		})
	}
}

// If the group's mode cannot be read, nobody can tell whether the deletion is
// still wanted. That includes a group that no longer exists.
func TestProcessJob_UnknownModeIsNotDeleted(t *testing.T) {
	svc, cleaner := newSunsetHoldService(t)
	svc.diskGroups = &mockDiskGroupModeReader{} // GetByID fails
	client := &mockIntegration{}
	job := sunsetJob(client)
	groupID := uint(1)
	job.DiskGroupID = &groupID

	svc.processJob(job)

	if client.deleteCalls != 0 {
		t.Error("deleted media although its disk group could not be loaded")
	}
	if svc.Failed() != 1 {
		t.Errorf("failed = %d, want 1", svc.Failed())
	}
	if !slices.Contains(cleaner.unclaimedIDs, testHoldID) {
		t.Error("the sunset hold was not released")
	}
}

func TestQueueFromSunset_UnknownSettingsAreAnError(t *testing.T) {
	svc, _ := newSunsetHoldService(t)
	svc.clients = &configlessResolver{}
	if err := svc.QueueFromSunset(&db.SunsetQueueItem{ID: testHoldID, IntegrationID: 1, ExternalID: "7"}, 0); err == nil {
		t.Error("queued a deletion without knowing the import exclusion setting")
	}
}

// configlessResolver finds the client but fails to load its settings.
type configlessResolver struct{ mockClientResolver }

func (*configlessResolver) GetIntegrationConfig(uint) (*db.IntegrationConfig, error) {
	return nil, errors.New("database error")
}
