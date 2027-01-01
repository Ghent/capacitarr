package deletion

import (
	"errors"
	"slices"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
)

const requeueGroupID = uint(1)

// requeueJob is a live deletion of the item that every test here uses.
func requeueJob(trigger string, client integrations.MediaDeleter) deleteJob {
	groupID := requeueGroupID
	return deleteJob{
		Client:       client,
		Item:         integrations.MediaItem{Title: "Serenity", ExternalID: "7", IntegrationID: 1, Type: "movie", SizeBytes: 100},
		Trigger:      trigger,
		DiskGroupID:  &groupID,
		EnqueuedMode: db.ModeAuto,
	}
}

// newRequeueService returns a service that is not started, for a group in auto mode.
func newRequeueService(t *testing.T) (*DeletionService, *mockSunsetQueueCleaner) {
	t.Helper()
	svc, cleaner := newSunsetHoldService(t)
	svc.diskGroups = &mockDiskGroupModeReader{mode: db.ModeAuto}
	group := db.DiskGroup{ID: requeueGroupID, MountPath: "/media", Mode: db.ModeAuto}
	if err := svc.auditLog.(*AuditLogService).db.Create(&group).Error; err != nil {
		t.Fatal(err)
	}
	return svc, cleaner
}

func countCancelledAudits(t *testing.T, svc *DeletionService) int64 {
	t.Helper()
	var count int64
	if err := svc.auditLog.(*AuditLogService).db.Model(&db.AuditLogEntry{}).
		Where("action = ?", db.ActionCancelled).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	return count
}

func TestEnqueue_AfterCancelledJob(t *testing.T) {
	groupID := requeueGroupID
	modeChange := func(s *DeletionService) { s.ClearQueueForDiskGroup(groupID) }
	cancelItem := func(s *DeletionService) { s.CancelDeletion(&groupID, 1, "7") }
	snooze := func(s *DeletionService) { _, _ = s.SnoozeDeletionItem(&groupID, 1, "7") }

	tests := []struct {
		name    string
		cancel  func(*DeletionService)
		trigger string
		want    error
	}{
		{"mode change", modeChange, db.TriggerEngine, nil},
		{"queue cleared", func(s *DeletionService) { s.ClearQueue() }, db.TriggerEngine, nil},
		{"deletions turned off", func(s *DeletionService) { s.ReleaseQueue() }, db.TriggerEngine, nil},
		{"mode change, then approved", modeChange, db.TriggerApproval, nil},
		// An engine run that started before the user's choice must not undo it.
		{"item cancelled", cancelItem, db.TriggerEngine, ErrDeletionBusy},
		{"item snoozed", snooze, db.TriggerEngine, ErrDeletionBusy},
		{"item cancelled, then mode change", func(s *DeletionService) { cancelItem(s); modeChange(s) }, db.TriggerEngine, ErrDeletionBusy},
		{"item cancelled, then deleted by the user", cancelItem, db.TriggerUser, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, _ := newRequeueService(t)
			oldClient, newClient := &mockIntegration{}, &mockIntegration{}
			if err := svc.enqueue(requeueJob(db.TriggerEngine, oldClient)); err != nil {
				t.Fatalf("enqueue: %v", err)
			}
			tt.cancel(svc)

			if err := svc.enqueue(requeueJob(tt.trigger, newClient)); !errors.Is(err, tt.want) {
				t.Fatalf("enqueue after cancelling = %v, want %v", err, tt.want)
			}
			svc.drainAll()

			if oldClient.deleteCalls != 0 {
				t.Error("the cancelled job deleted its media")
			}
			wantCalls := 1
			if tt.want != nil {
				wantCalls = 0
			}
			if newClient.deleteCalls != wantCalls {
				t.Errorf("new job made %d deletions, want %d", newClient.deleteCalls, wantCalls)
			}
			if got := countCancelledAudits(t, svc); got != 1 {
				t.Errorf("%d cancelled audit entries, want 1 for the first job", got)
			}
		})
	}
}

// Only the job that belongs to an approval settles it. If the approval were accepted
// without such a job, it would stay approved forever.
func TestEnqueue_ApprovalNeedsItsOwnJob(t *testing.T) {
	approvalJob := func(entryID uint) deleteJob {
		job := requeueJob(db.TriggerApproval, &mockIntegration{})
		job.ApprovalEntryID = entryID
		return job
	}
	tests := []struct {
		name  string
		first deleteJob
		want  error
	}{
		{"same approval", approvalJob(1), nil},
		{"another approval", approvalJob(2), ErrDeletionBusy},
		{"deleted by the user", requeueJob(db.TriggerUser, &mockIntegration{}), ErrDeletionBusy},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, _ := newRequeueService(t)
			if err := svc.enqueue(tt.first); err != nil {
				t.Fatalf("enqueue: %v", err)
			}
			if err := svc.enqueue(approvalJob(1)); !errors.Is(err, tt.want) {
				t.Errorf("enqueue while queued = %v, want %v", err, tt.want)
			}
			svc.dequeueJob()
			if err := svc.enqueue(approvalJob(1)); !errors.Is(err, ErrDeletionBusy) {
				t.Errorf("enqueue while running = %v, want ErrDeletionBusy", err)
			}
		})
	}
}

// A replaced job is not processed, so its new job must still be cancellable.
func TestEnqueue_ReplacementCanBeCancelled(t *testing.T) {
	groupID := requeueGroupID
	svc, _ := newRequeueService(t)
	client := &mockIntegration{}
	for range 2 {
		if err := svc.enqueue(requeueJob(db.TriggerEngine, client)); err != nil {
			t.Fatalf("enqueue: %v", err)
		}
		svc.ClearQueueForDiskGroup(groupID)
	}
	svc.drainAll()
	if client.deleteCalls != 0 {
		t.Error("deleted a cancelled item")
	}
}

// The worker may be about to finish the cancelled job, or be past the point where
// it can stop, so the new job is refused and reported.
func TestEnqueue_CancelledJobInFlight(t *testing.T) {
	svc, _ := newRequeueService(t)
	client := &mockIntegration{}
	if err := svc.enqueue(requeueJob(db.TriggerEngine, client)); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	job, _ := svc.dequeueJob()
	if err := svc.enqueue(requeueJob(db.TriggerEngine, client)); err != nil {
		t.Errorf("enqueue behind a running job = %v, want nil", err)
	}
	svc.ClearQueueForDiskGroup(requeueGroupID)
	if err := svc.enqueue(requeueJob(db.TriggerEngine, client)); !errors.Is(err, ErrDeletionBusy) {
		t.Errorf("enqueue behind a cancelled running job = %v, want ErrDeletionBusy", err)
	}

	svc.processJob(job)
	if client.deleteCalls != 0 {
		t.Error("deleted a cancelled item")
	}
	if err := svc.enqueue(requeueJob(db.TriggerEngine, client)); err != nil {
		t.Errorf("enqueue after the job finished = %v, want nil", err)
	}
}

// The worker never sees a replaced job, so replacing it must settle its hold.
func TestEnqueue_ReplacedJobSettlesItsHold(t *testing.T) {
	tests := []struct {
		name          string
		cancel        func(*DeletionService)
		wantUnclaimed int
		wantCancelled int
	}{
		{"mode change", func(s *DeletionService) { s.ClearQueueForDiskGroup(requeueGroupID) }, 0, 1},
		{"deletions turned off", func(s *DeletionService) { s.ReleaseQueue() }, 1, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, cleaner := newRequeueService(t)
			old := requeueJob(db.TriggerEngine, &mockIntegration{})
			old.SunsetQueueItemID = testHoldID
			if err := svc.enqueue(old); err != nil {
				t.Fatalf("enqueue: %v", err)
			}
			tt.cancel(svc)
			if err := svc.enqueue(requeueJob(db.TriggerEngine, &mockIntegration{})); err != nil {
				t.Fatalf("enqueue: %v", err)
			}
			if len(cleaner.unclaimedIDs) != tt.wantUnclaimed || len(cleaner.cancelledIDs) != tt.wantCancelled {
				t.Errorf("hold released %d times and removed %d times, want %d and %d",
					len(cleaner.unclaimedIDs), len(cleaner.cancelledIDs), tt.wantUnclaimed, tt.wantCancelled)
			}
		})
	}
}

// Titles are not unique, so every audit entry needs the app and the ID of its item.
func TestAuditEntriesHaveIdentity(t *testing.T) {
	groupID := requeueGroupID
	tests := []struct {
		name   string
		act    func(*DeletionService)
		client *mockIntegration
		dryRun bool
		want   []string
	}{
		{name: "deleted", client: &mockIntegration{}, want: []string{db.ActionPendingDelete, db.ActionDeleted}},
		{name: "failed", client: &mockIntegration{deleteErr: errors.New("no answer")}, want: []string{db.ActionPendingDelete, db.ActionFailed}},
		{name: "dry run", client: &mockIntegration{}, dryRun: true, want: []string{db.ActionDryDelete}},
		{name: "cancelled", client: &mockIntegration{}, act: func(s *DeletionService) { s.CancelDeletion(&groupID, 1, "7") }, want: []string{db.ActionCancelled}},
	}
	for _, tt := range tests {
		for _, trigger := range []string{db.TriggerEngine, db.TriggerUser, db.TriggerApproval} {
			t.Run(tt.name+" by "+trigger, func(t *testing.T) {
				svc, _ := newRequeueService(t)
				job := requeueJob(trigger, tt.client)
				job.ForceDryRun = tt.dryRun
				if err := svc.enqueue(job); err != nil {
					t.Fatalf("enqueue: %v", err)
				}
				if tt.act != nil {
					tt.act(svc)
				}
				svc.drainAll()

				var entries []db.AuditLogEntry
				if err := svc.auditLog.(*AuditLogService).db.Order("id").Find(&entries).Error; err != nil {
					t.Fatal(err)
				}
				actions := make([]string, 0, len(entries))
				for _, e := range entries {
					actions = append(actions, e.Action)
					if e.IntegrationID == nil || *e.IntegrationID != 1 || e.ExternalID != "7" {
						t.Errorf("%s entry has app %v and ID %q, want 1 and 7", e.Action, e.IntegrationID, e.ExternalID)
					}
				}
				if !slices.Equal(actions, tt.want) {
					t.Errorf("actions = %q, want %q", actions, tt.want)
				}
			})
		}
	}
}
