package deletion

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"runtime/debug"
	"slices"
	"sort"

	"capacitarr/internal/db"
	"capacitarr/internal/events"
)

// SignalBatchSize tells the deletion service how many items were queued in this
// engine cycle. When all items are processed, DeletionBatchCompleteEvent is
// published. If count is 0 (no items to process), the event is published
// immediately — the DeletionService owns this event.
//
// The cancellation skip-list is NOT cleared here. Cancellations must survive
// until processJob honours them; a later engine cycle can otherwise wipe a
// skip-list entry for an item still sitting in the grace-period queue.
func (s *DeletionService) SignalBatchSize(count int) {
	if count == 0 {
		s.bus.Publish(events.DeletionBatchCompleteEvent{
			Succeeded: 0,
			Failed:    0,
		})
		return
	}
	s.batchExpected.Store(int64(count))
	s.batchProcessed.Store(0)
	s.batchSucceeded.Store(0)
	s.batchFailed.Store(0)
}

func (s *DeletionService) worker() {
	defer close(s.done)
	defer func() {
		if r := recover(); r != nil {
			slog.Error("Panic recovered in deletion worker", "component", "services", "panic", r)
		}
	}()

	for {
		select {
		case <-s.stopCh:
			// Shutdown must not delete anything still in its grace period.
			s.releaseQueue()
			return
		case <-s.notify:
			// Something happened — check if grace period has expired and we should drain
			if !s.graceActive.Load() && s.queueLen() > 0 {
				s.drainRecovering()
				if !s.Busy() {
					s.bus.Publish(events.DeletionsIdleEvent{})
				}
			}
		}
	}
}

// releaseInFlight drops a job that was taken from the queue during shutdown. Starting
// it would only leave an app working without anybody waiting for the result.
func (s *DeletionService) releaseInFlight(job deleteJob) {
	s.settleHold(job)
	s.clearInFlight(job)
}

// releaseQueue drops queued jobs without processing them. Sunset holds are
// released for retry, or removed if the user cancelled the job. Approvals are
// reset by RecoverOrphans at startup, and engine jobs are re-evaluated on the
// next run.
func (s *DeletionService) releaseQueue() {
	s.graceTimerMu.Lock()
	if s.graceTimer != nil {
		s.graceTimer.Stop()
		s.graceTimer = nil
	}
	s.graceTimerMu.Unlock()
	s.graceActive.Store(false)

	s.queuedMu.Lock()
	jobs := s.queuedItems
	s.queuedItems = nil
	s.queuedMu.Unlock()

	for _, job := range jobs {
		s.settleHold(job)
	}

	if len(jobs) > 0 {
		slog.Info("Released queued deletions on shutdown without processing them",
			"component", "services", "count", len(jobs))
	}
}

// drainAll processes all items currently in the queue. Items added during
// draining are also processed (no new grace period until we've fully drained).
func (s *DeletionService) drainAll() {
	s.processing.Store(true)
	defer s.processing.Store(false)

	// Stop the grace timer if it's still running (e.g., notified as it expired)
	s.graceTimerMu.Lock()
	if s.graceTimer != nil {
		s.graceTimer.Stop()
		s.graceTimer = nil
	}
	s.graceTimerMu.Unlock()
	s.graceActive.Store(false)

	// For non-batch items (e.g., approval queue approvals), SignalBatchSize()
	// was never called, so batchExpected is 0. Initialize batch tracking from
	// the current queue size so publishProgress() reports meaningful percentages
	// and checkBatchComplete() fires when all items are processed.
	if s.batchExpected.Load() == 0 {
		qs := int64(s.queueLen())
		if qs > 0 {
			s.batchExpected.Store(qs)
			s.batchProcessed.Store(0)
			s.batchSucceeded.Store(0)
			s.batchFailed.Store(0)
		}
	}

	// Sort queued items by score descending so the highest-priority items are
	// processed first. This centralises deletion ordering in DeletionService
	// rather than relying on callers to enqueue in the correct order. Without
	// this, callers like Escalate() that order by time instead of score would
	// cause low-score items to be deleted before high-score items.
	s.queuedMu.Lock()
	sort.SliceStable(s.queuedItems, func(i, j int) bool {
		return s.queuedItems[i].Score > s.queuedItems[j].Score
	})
	s.queuedMu.Unlock()

drainLoop:
	for {
		job, ok := s.dequeueJob()
		if !ok {
			break
		}

		// Check for stop signal between jobs
		select {
		case <-s.stopCh:
			s.releaseInFlight(job)
			break drainLoop
		default:
		}

		// Jobs that processJob will cancel do not wait for the rate limiter, so
		// clearing a long queue is quick. Every other job still waits, which
		// leaves time to cancel it.
		if s.willCancel(job) {
			s.processJob(job)
			continue
		}

		if err := s.rateLimiter.Wait(s.stopCtx); err != nil {
			s.releaseInFlight(job)
			break drainLoop
		}
		s.processJob(job)
	}
}

// willCancel reports whether processJob will cancel a job instead of deleting it:
// the user cancelled it, or since it was queued, a rule protects it or its disk group
// was paused or changed its mode.
func (s *DeletionService) willCancel(job deleteJob) bool {
	if s.isJobCancelled(job) {
		return true
	}
	if paused, err := s.isPaused(job); err == nil && paused {
		return true
	}
	if protection, err := s.findProtection(job); err == nil && protection != nil {
		return true
	}
	if job.EnqueuedMode == "" {
		return false
	}
	currentMode, err := s.resolveCurrentMode(job.DiskGroupID)
	return err == nil && currentMode != job.EnqueuedMode
}

// processJob handles a single deletion job.
func (s *DeletionService) processJob(job deleteJob) {
	s.currentlyDeleting.Store(job.Item.Title)
	defer s.currentlyDeleting.Store("")
	defer s.clearInFlight(job)
	defer s.checkBatchComplete()
	defer s.recoverJob(job, s.processed.Load()+s.failed.Load())

	// Marshal score factors early so all code paths, including cancellation, can
	// show in the audit log what score the item had.
	factorsJSON := marshalFactors(job)

	// Check cancellation skip-list before doing any work.
	if s.isJobCancelled(job) {
		s.finishCancelled(job, factorsJSON, reasonCancelled)
		return
	}

	// Defense-in-depth: if the execution mode changed since this job was enqueued,
	// treat it as cancelled. This catches items that were dequeued between the
	// ClearQueue() call and the mode change, or race conditions where the worker
	// dequeues an item just before ClearQueue() marks it.
	// Uses the per-disk-group mode when DiskGroupID is available, falling back
	// to DefaultDiskGroupMode for jobs without a group (shouldn't happen, but
	// keeps the safety net).
	if job.EnqueuedMode != "" {
		currentMode, err := s.resolveCurrentMode(job.DiskGroupID)
		if err != nil {
			s.failUnchecked(job, "check execution mode", err)
			return
		}
		if currentMode != job.EnqueuedMode {
			// Leaving sunset mode cancels the group's holds.
			s.queuedMu.Lock()
			s.markJob(job.key(), cancelDismiss)
			s.queuedMu.Unlock()
			s.finishCancelled(job, factorsJSON, "execution mode changed since enqueue")
			return
		}
	}

	// The group may have been paused since the engine queued this job.
	paused, err := s.isPaused(job)
	if err != nil {
		s.failUnchecked(job, "check for a pause", err)
		return
	}
	if paused {
		s.finishCancelled(job, factorsJSON, "cleanup of the disk group is paused")
		return
	}

	// The sunset queue is the authority on its holds. Cancelling one there can
	// race with the handoff, so check again right before deleting.
	if job.SunsetQueueItemID != 0 {
		claimed, err := s.sunsetCleaner.IsClaimed(job.SunsetQueueItemID)
		if err != nil {
			s.failUnchecked(job, "check sunset hold", err)
			return
		}
		if !claimed {
			s.finishCancelled(job, factorsJSON, "sunset hold was removed or rescheduled")
			return
		}
	}

	// The rules may have changed since the job was queued. This also covers items that
	// the user deleted or approved.
	protection, err := s.findProtection(job)
	if err != nil {
		s.failUnchecked(job, "check protection rules", err)
		s.returnApproval(job)
		return
	}
	if protection != nil {
		// Show the rule in the audit log instead of the old score.
		job.Score, job.Factors = 0, protection.Factors
		s.finishCancelled(job, marshalFactors(job), "protected by a rule: "+protection.Reason)
		s.returnApproval(job)
		return
	}

	// Re-read DeletionsEnabled at processing time (not enqueue time) as a safety net.
	deletionsEnabled := false
	if prefs, err := s.settings.GetPreferences(); err == nil {
		deletionsEnabled = prefs.DeletionsEnabled
	}

	if !deletionsEnabled || job.ForceDryRun {
		s.executeDryRun(job, factorsJSON, deletionsEnabled)
		return
	}

	if !s.beginDeletion(job) {
		s.finishCancelled(job, factorsJSON, reasonCancelled)
		return
	}
	s.executeDeletion(job, factorsJSON)
}

// isPaused reports whether a job must not run, because its disk group is paused. Only
// the engine is paused. What the user deletes or approves is still deleted.
func (s *DeletionService) isPaused(job deleteJob) (bool, error) {
	if job.Trigger != db.TriggerEngine || job.DiskGroupID == nil || s.diskGroups == nil {
		return false, nil
	}
	group, err := s.diskGroups.GetByID(*job.DiskGroupID)
	if err != nil {
		return false, fmt.Errorf("load disk group %d: %w", *job.DiskGroupID, err)
	}
	return group.Paused(), nil
}

// findProtection returns the rule that protects the item of a job, or nil.
func (s *DeletionService) findProtection(job deleteJob) (*Protection, error) {
	return s.protection.FindProtection(job.Item.IntegrationID, job.Item.ExternalID, job.CollectionGroup)
}

// failUnchecked fails a job without deleting anything, because a check that it
// depends on could not be made.
func (s *DeletionService) failUnchecked(job deleteJob, check string, err error) {
	slog.Error("Failed a safety check — not deleting", "component", "services",
		"check", check, "media", job.Item.Title, "sunsetItemID", job.SunsetQueueItemID, "error", err)
	s.failed.Add(1)
	s.batchFailed.Add(1)
	s.settleHold(job)
	s.bus.Publish(events.DeletionFailedEvent{
		MediaName:     job.Item.Title,
		MediaType:     string(job.Item.Type),
		IntegrationID: job.Item.IntegrationID,
		Error:         fmt.Sprintf("%s: %v", check, err),
	})
	s.publishProgress()
}

// reasonCancelled is the reason of a job that the user cancelled.
const reasonCancelled = "job was cancelled"

// finishCancelled records a job that ends without deleting anything.
func (s *DeletionService) finishCancelled(job deleteJob, factorsJSON []byte, reason string) {
	s.processed.Add(1)
	s.batchSucceeded.Add(1)
	s.settleHold(job)
	s.recordCancelled(job, factorsJSON, reason)
	s.publishProgress()
}

// marshalFactors returns a job's score factors as JSON for the audit log.
func marshalFactors(job deleteJob) []byte {
	if job.Factors == nil {
		return []byte("[]")
	}
	factorsJSON, err := json.Marshal(job.Factors)
	if err != nil {
		slog.Error("Failed to marshal score factors", "component", "services", "error", err)
		return []byte("[]")
	}
	return factorsJSON
}

// recordCancelled writes the audit entry and the event of a cancelled job. It
// leaves the batch counters alone, which belong to the worker.
func (s *DeletionService) recordCancelled(job deleteJob, factorsJSON []byte, reason string) {
	logEntry := db.AuditLogEntry{
		MediaName:       job.Item.Title,
		MediaType:       string(job.Item.Type),
		ScoreDetails:    string(factorsJSON),
		Action:          db.ActionCancelled,
		SizeBytes:       job.Item.SizeBytes,
		Score:           job.Score,
		Trigger:         job.Trigger,
		DiskGroupID:     job.DiskGroupID,
		CollectionGroup: job.CollectionGroup,
	}
	if err := s.auditLog.Create(logEntry); err != nil {
		slog.Error("Failed to create audit log entry", "component", "services", "error", err)
	}

	event := events.DeletionCancelledEvent{
		MediaName: job.Item.Title,
		MediaType: string(job.Item.Type),
		SizeBytes: job.Item.SizeBytes,
	}
	if reason != reasonCancelled {
		event.Reason = reason
	}
	s.bus.Publish(event)

	slog.Info("Deletion cancelled", "component", "services",
		"media", job.Item.Title, "reason", reason)
}

// drainRecovering runs drainAll and keeps the worker alive if it panics outside
// processJob, which recovers its own panics. Each panic consumes a job, so
// retrying the rest of the queue terminates.
func (s *DeletionService) drainRecovering() {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("Panic recovered while draining deletion queue", "component", "services",
				"panic", r, "stack", string(debug.Stack()))
			// The abandoned job would otherwise block the same item from being
			// queued again. Only this goroutine puts jobs in flight.
			s.queuedMu.Lock()
			abandoned := slices.Collect(maps.Values(s.inFlight))
			s.queuedMu.Unlock()
			for _, job := range abandoned {
				s.settleHold(job)
				s.clearInFlight(job)
			}
			s.poke()
		}
	}()
	s.drainAll()
}

// recoverJob turns a panic in processJob into a failed deletion so the remaining
// queue is still processed. If the job was already counted, the media operation
// had finished and only the cleanup after it panicked.
func (s *DeletionService) recoverJob(job deleteJob, countedBefore int64) {
	r := recover()
	if r == nil {
		return
	}
	slog.Error("Panic recovered while processing deletion", "component", "services",
		"media", job.Item.Title, "panic", r, "stack", string(debug.Stack()))
	if s.processed.Load()+s.failed.Load() != countedBefore {
		return
	}
	s.failed.Add(1)
	s.batchFailed.Add(1)
	s.settleHold(job)
	s.bus.Publish(events.DeletionFailedEvent{
		MediaName:     job.Item.Title,
		MediaType:     string(job.Item.Type),
		IntegrationID: job.Item.IntegrationID,
		Error:         fmt.Sprintf("internal error: %v", r),
	})
	s.publishProgress()
}

// publishProgress publishes a DeletionProgressEvent with the current batch
// progress counters. Called after each job completes (success, failure, or
// dry-run) to provide real-time progress data for the frontend.
func (s *DeletionService) publishProgress() {
	s.bus.Publish(events.DeletionProgressEvent{
		CurrentItem: s.CurrentlyDeleting(),
		QueueDepth:  s.queueLen(),
		Processed:   int(s.batchSucceeded.Load()) + int(s.batchFailed.Load()),
		Succeeded:   int(s.batchSucceeded.Load()),
		Failed:      int(s.batchFailed.Load()),
		BatchTotal:  int(s.batchExpected.Load()),
	})
}

// checkBatchComplete increments the batch processed counter and publishes
// DeletionBatchCompleteEvent when all expected items have been processed.
func (s *DeletionService) checkBatchComplete() {
	expected := s.batchExpected.Load()
	if expected <= 0 {
		return
	}

	processed := s.batchProcessed.Add(1)
	if processed >= expected {
		s.bus.Publish(events.DeletionBatchCompleteEvent{
			Succeeded: int(s.batchSucceeded.Load()),
			Failed:    int(s.batchFailed.Load()),
		})
		s.batchExpected.Store(0) // reset for next cycle
	}
}
