package deletion

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/events"
	"capacitarr/internal/integrations"
)

// executeDryRun handles the dry-delete path: logs the action but does not
// actually remove the file from the media server.
func (s *DeletionService) executeDryRun(job deleteJob, factorsJSON []byte, deletionsEnabled bool) {
	s.processed.Add(1)
	s.batchSucceeded.Add(1)

	var integrationID *uint
	if job.Item.IntegrationID != 0 {
		integrationID = &job.Item.IntegrationID
	}
	logEntry := db.AuditLogEntry{
		MediaName:       job.Item.Title,
		MediaType:       string(job.Item.Type),
		IntegrationID:   integrationID,
		ExternalID:      job.Item.ExternalID,
		ScoreDetails:    string(factorsJSON),
		Action:          db.ActionDryDelete,
		SizeBytes:       job.Item.SizeBytes,
		Score:           job.Score,
		Trigger:         job.Trigger,
		DryRunReason:    determineDryRunReason(deletionsEnabled, job.ForceDryRun),
		DiskGroupID:     job.DiskGroupID,
		CollectionGroup: job.CollectionGroup,
	}
	if err := s.auditLog.Create(logEntry); err != nil {
		slog.Error("Failed to create audit log entry", "component", "services", "error", err)
	}

	s.bus.Publish(events.DeletionDryRunEvent{
		MediaName: job.Item.Title,
		MediaType: string(job.Item.Type),
		SizeBytes: job.Item.SizeBytes,
	})
	s.publishProgress()

	// Return approval queue items to pending after dry-delete so the user
	// can approve again when deletions are actually enabled.
	s.returnApproval(job)

	// Kill switch / simulate must not consume a sunset hold. Unclaim expired_at
	// so status stays pending and labels/posters remain (spec §6.3).
	if job.SunsetQueueItemID != 0 && s.sunsetCleaner != nil {
		if err := s.sunsetCleaner.UnclaimExpired(job.SunsetQueueItemID); err != nil {
			slog.Error("Failed to unclaim sunset item after simulated delete",
				"component", "services", "sunsetItemID", job.SunsetQueueItemID, "error", err)
		}
	}

	slog.Info("Dry-Delete completed", "component", "services",
		"media", job.Item.Title, "action", "Dry-Delete", "freed", job.Item.SizeBytes)
}

// returnApproval makes the approval of a job that deleted nothing pending again.
func (s *DeletionService) returnApproval(job deleteJob) {
	if job.ApprovalEntryID == 0 || s.approvalReturner == nil {
		return
	}
	if err := s.approvalReturner.ReturnToPending(job.ApprovalEntryID); err != nil {
		slog.Error("Failed to return an item to the approval queue",
			"component", "services", "entryID", job.ApprovalEntryID, "error", err)
	}
}

// executeDeletion performs the actual media file deletion via the integration
// client, updates stats, logs the audit entry, and cleans up related queues.
func (s *DeletionService) executeDeletion(job deleteJob, factorsJSON []byte) {
	// Nil-safety check for dry-run jobs that have no client
	if job.Client == nil {
		slog.Error("Deletion job has nil client — cannot perform actual deletion",
			"component", "services", "media", job.Item.Title,
			"enqueuedMode", job.EnqueuedMode, "forceDryRun", job.ForceDryRun)
		s.failed.Add(1)
		s.batchFailed.Add(1)
		s.settleHold(job)
		s.publishProgress()
		return
	}
	logEntry := db.AuditLogEntry{
		MediaName:       job.Item.Title,
		MediaType:       string(job.Item.Type),
		ScoreDetails:    string(factorsJSON),
		Action:          db.ActionPendingDelete,
		SizeBytes:       job.Item.SizeBytes,
		Score:           job.Score,
		Trigger:         job.Trigger,
		DiskGroupID:     job.DiskGroupID,
		CollectionGroup: job.CollectionGroup,
	}
	// Lets SunsetService.RecoverClaims find this entry after a crash.
	if job.SunsetQueueItemID != 0 {
		logEntry.IntegrationID = &job.Item.IntegrationID
		logEntry.ExternalID = job.Item.ExternalID
	}
	intentID, intentErr := s.auditLog.LogSent(logEntry)
	if intentErr != nil {
		slog.Error("Failed to write pending delete audit — aborting live delete",
			"component", "services", "media", job.Item.Title, "error", intentErr)
		s.failed.Add(1)
		s.batchFailed.Add(1)
		s.settleHold(job)
		s.publishProgress()
		return
	}

	err := job.Client.DeleteMediaItem(job.Item, s.deleteOptions(job))
	switch {
	case err == nil:
	case errors.Is(err, integrations.ErrItemNotRemoved):
		s.reportNotRemoved(job, err)
	case errors.Is(err, integrations.ErrDeletionInterrupted):
		// The hold stays claimed until the next start. The audit log gets no result.
		slog.Warn("Stopped waiting for a deletion, because Capacitarr is shutting down",
			"component", "services", "media", job.Item.Title)
		return
	case errors.Is(err, integrations.ErrDeletionStuck) && job.DiskGroupID != nil:
		s.failed.Add(1)
		s.batchFailed.Add(1)
		s.settleHold(job)
		s.pauseForStuck(job, intentID, err)
		s.publishProgress()
		return
	default:
		slog.Error("Deletion failed", "component", "services", "item", job.Item.Title, "error", err)
		s.failed.Add(1)
		s.batchFailed.Add(1)
		s.settleHold(job)

		// Without a disk group there is nothing to pause, but the result is unknown too.
		if !errors.Is(err, integrations.ErrDeletionStuck) {
			if failErr := s.auditLog.LogFailed(intentID); failErr != nil {
				s.auditFailIntentFailures.Add(1)
				slog.Error("Failed to log a failed deletion", "component", "services",
					"auditID", intentID, "media", job.Item.Title, "error", failErr)
			}
		}

		s.publishFailed(job, err)
		s.publishProgress()
		return
	}

	s.processed.Add(1)
	s.batchSucceeded.Add(1)
	s.completeDeletion(job, intentID)
}

func (s *DeletionService) deleteOptions(job deleteJob) integrations.DeleteOptions {
	return integrations.DeleteOptions{
		AddImportExclusion: job.AddImportExclusion,
		CheckInterval:      s.checkInterval,
		StallTimeout:       s.stallTimeout,
		Cancel:             s.stopCh,
	}
}

func (s *DeletionService) publishFailed(job deleteJob, err error) {
	s.bus.Publish(events.DeletionFailedEvent{
		MediaName:     job.Item.Title,
		MediaType:     string(job.Item.Type),
		IntegrationID: job.Item.IntegrationID,
		Error:         err.Error(),
	})
}

func (s *DeletionService) reportNotRemoved(job deleteJob, err error) {
	slog.Error("The files are deleted, but the item is still in the app's library",
		"component", "services", "media", job.Item.Title, "error", err)
	s.bus.Publish(events.ItemNotRemovedEvent{
		MediaName:     job.Item.Title,
		IntegrationID: job.Item.IntegrationID,
		Error:         err.Error(),
	})
}

// completeDeletion records that the media of a job is gone.
func (s *DeletionService) completeDeletion(job deleteJob, intentID uint) {
	// Increment deleted counter and freed bytes on the engine run stats row
	if err := s.engine.IncrementDeletedStats(job.RunStatsID, job.Item.SizeBytes); err != nil {
		slog.Error("Failed to increment engine deleted stats", "component", "services", "error", err)
	}

	// Increment lifetime stats
	if err := s.metrics.IncrementDeletionStats(job.Item.SizeBytes); err != nil {
		slog.Error("Failed to increment lifetime deletion stats", "component", "services", "error", err)
	}

	if err := s.auditLog.LogDeleted(intentID); err != nil {
		s.auditPostDeleteFailures.Add(1)
		slog.Error("Failed to log a finished deletion",
			"component", "services", "auditID", intentID, "media", job.Item.Title, "error", err)
	}

	s.bus.Publish(events.DeletionSuccessEvent{
		MediaName:       job.Item.Title,
		MediaType:       string(job.Item.Type),
		SizeBytes:       job.Item.SizeBytes,
		IntegrationID:   job.Item.IntegrationID,
		CollectionGroup: job.CollectionGroup,
	})
	s.publishProgress()

	s.postDeletion(job)

	slog.Info("Deletion completed", "component", "services",
		"media", job.Item.Title, "action", "Deleted", "freed", job.Item.SizeBytes)
}

// postDeletion cleans up approval and sunset queue entries after a successful
// actual deletion.
func (s *DeletionService) postDeletion(job deleteJob) {
	// Clean up the approval queue entry after successful actual deletion.
	if job.ApprovalEntryID != 0 && s.approvalReturner != nil {
		if err := s.approvalReturner.RemoveEntry(job.ApprovalEntryID); err != nil {
			slog.Error("Failed to clean up approval entry after deletion",
				"component", "services", "entryID", job.ApprovalEntryID, "error", err)
		}
	}

	// Clean up the sunset queue entry after successful actual deletion.
	if job.SunsetQueueItemID != 0 && s.sunsetCleaner != nil {
		if err := s.sunsetCleaner.RemoveCompleted(job.SunsetQueueItemID); err != nil {
			slog.Error("Failed to clean up sunset queue entry after deletion",
				"component", "services", "sunsetItemID", job.SunsetQueueItemID, "error", err)
		}
	}
}

// resolveCurrentMode returns the current execution mode for a deletion job: the
// mode of its disk group, or DefaultDiskGroupMode for a job without a group. A
// group that cannot be loaded, or no longer exists, is an error, because then
// nobody can tell whether the deletion is still wanted.
func (s *DeletionService) resolveCurrentMode(diskGroupID *uint) (string, error) {
	if diskGroupID != nil && s.diskGroups != nil {
		group, err := s.diskGroups.GetByID(*diskGroupID)
		if err != nil {
			return "", fmt.Errorf("load disk group %d: %w", *diskGroupID, err)
		}
		return group.Mode, nil
	}
	// Fallback for jobs without a disk group (shouldn't happen for engine jobs)
	prefs, err := s.settings.GetPreferences()
	if err != nil {
		return "", fmt.Errorf("load default disk group mode: %w", err)
	}
	return prefs.DefaultDiskGroupMode, nil
}

// determineDryRunReason returns the structured reason for a dry-run.
// Returns "deletions_disabled" if deletions are globally disabled,
// "execution_mode" if the job was forced to dry-run by the execution mode,
// or "" if the job is not a dry-run.
func determineDryRunReason(deletionsEnabled, forceDryRun bool) string {
	if !deletionsEnabled {
		return db.DryRunReasonDeletionsDisabled
	}
	if forceDryRun {
		return db.DryRunReasonExecutionMode
	}
	return db.DryRunReasonNone
}

// SnoozeDeletionItem encapsulates the multi-step snooze workflow: look up the
// queued item by its hold identity, cancel the deletion, read the snooze
// duration from preferences, and create a snoozed entry in the approval queue.
// Returns the snoozedUntil time on success, or ErrDeletionNotQueued if the item
// is not in the queue.
func (s *DeletionService) SnoozeDeletionItem(diskGroupID *uint, integrationID uint, externalID string) (*time.Time, error) {
	// Look up the item in the queue to get its title and type for display
	queuedItem := s.FindQueuedItem(diskGroupID, integrationID, externalID)
	if queuedItem == nil {
		return nil, ErrDeletionNotQueued
	}

	// Remove from deletion queue. This fails if the item was processed since the lookup.
	job, found := s.markCancelled(diskGroupID, integrationID, externalID)
	if !found {
		return nil, ErrDeletionNotQueued
	}
	// Remove the sunset hold last. Without the hold or the snooze, an engine run
	// could pick the item again.
	defer s.dismissHolds(job)

	// Get snooze duration from preferences
	prefs, err := s.settings.GetPreferences()
	if err != nil {
		return nil, fmt.Errorf("failed to load preferences for snooze: %w", err)
	}

	// Create snoozed entry in approval queue
	snoozedUntil, err := s.approvalSnoozer.CreateSnoozedEntry(queuedItem.MediaName, queuedItem.MediaType, integrationID, externalID, diskGroupID, prefs.SnoozeDurationHours)
	if err != nil {
		return nil, fmt.Errorf("failed to create snoozed entry: %w", err)
	}

	return snoozedUntil, nil
}
