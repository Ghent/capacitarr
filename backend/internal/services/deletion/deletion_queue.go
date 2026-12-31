package deletion

import (
	"errors"
	"log/slog"
	"slices"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/events"
)

// ErrDeletionQueueFull is returned when enqueue would exceed the 500-item cap.
var ErrDeletionQueueFull = errors.New("deletion queue is full")

// ErrDeletionNotQueued is returned when an item is not, or no longer, in the deletion queue.
var ErrDeletionNotQueued = errors.New("item not found in deletion queue")

// ErrDeletionAmbiguous is returned when a title matches several queued items.
var ErrDeletionAmbiguous = errors.New("several queued items have this name and type")

// ErrDeletionBusy is returned when an item cannot be queued because an earlier
// job for it is still finishing. The caller can retry later.
var ErrDeletionBusy = errors.New("an earlier deletion of this item is still finishing")

// enqueue enqueues a media item for background deletion.
// Starts or resets the grace period timer.
// Jobs with the same hold identity already queued or in-flight are treated as success
// (idempotent) so concurrent sunset/approval handoffs do not double-delete.
//
// A cancelled job deletes nothing, so it must not swallow a new job. If it is
// still queued, the new job replaces it. The new job gets ErrDeletionBusy instead if
//   - the cancelled job is in flight;
//   - the user cancelled this very item and the new job is from the engine, whose
//     run may have started before that; or
//   - the new job is for a sunset hold or an approval that the earlier job will not
//     settle, which would leave the hold or the approval stuck.
func (s *DeletionService) enqueue(job deleteJob) error {
	key := job.key()

	s.queuedMu.Lock()
	for i, existing := range s.queuedItems {
		if existing.key() != key {
			continue
		}
		cause, cancelled := s.cancelCauseOf(existing)
		busy := cancelled && cause == cancelItem && job.Trigger == db.TriggerEngine
		if job.SunsetQueueItemID != 0 {
			busy = cancelled || existing.SunsetQueueItemID != job.SunsetQueueItemID
		}
		if job.ApprovalEntryID != 0 && !cancelled {
			busy = existing.ApprovalEntryID != job.ApprovalEntryID
		}
		if cancelled && !busy {
			s.queuedItems[i] = job
			s.cancelled.Delete(key)
		}
		queueSize := len(s.queuedItems)
		s.queuedMu.Unlock()

		switch {
		case busy:
			return s.refuseBusy(job)
		case cancelled:
			// The worker never sees the replaced job, so finish it here.
			s.settleHoldAs(existing, cause)
			if existing.ApprovalEntryID != job.ApprovalEntryID {
				s.returnApproval(existing)
			}
			s.recordCancelled(existing, marshalFactors(existing), "replaced by a new deletion after it was cancelled")
			s.announceQueued(job, queueSize)
		}
		return nil
	}
	if existing, ok := s.inFlight[key]; ok {
		busy := job.SunsetQueueItemID != 0 || job.ApprovalEntryID != 0 || s.isJobCancelled(existing)
		s.queuedMu.Unlock()
		if busy {
			return s.refuseBusy(job)
		}
		return nil
	}
	if len(s.queuedItems) >= 500 {
		s.queuedMu.Unlock()
		s.queueFullRejections.Add(1)
		if s.queueFullSignaled.CompareAndSwap(false, true) {
			s.bus.Publish(events.DeletionQueueFullEvent{
				QueueSize: 500,
				MediaName: job.Item.Title,
			})
		}
		return ErrDeletionQueueFull
	}
	s.queuedItems = append(s.queuedItems, job)
	queueSize := len(s.queuedItems)
	s.queueFullSignaled.Store(false)
	s.queuedMu.Unlock()

	s.announceQueued(job, queueSize)
	return nil
}

// refuseBusy logs and returns ErrDeletionBusy, so a skipped item is never silent.
func (s *DeletionService) refuseBusy(job deleteJob) error {
	slog.Info("Not queued — an earlier deletion of this item is still finishing",
		"component", "services", "media", job.Item.Title, "trigger", job.Trigger)
	return ErrDeletionBusy
}

// announceQueued publishes a newly queued job and restarts the grace period.
func (s *DeletionService) announceQueued(job deleteJob, queueSize int) {
	s.bus.Publish(events.DeletionQueuedEvent{
		MediaName:     job.Item.Title,
		MediaType:     string(job.Item.Type),
		SizeBytes:     job.Item.SizeBytes,
		IntegrationID: job.Item.IntegrationID,
	})

	// Reset grace period if not currently processing
	if !s.processing.Load() {
		s.resetGracePeriod(queueSize)
	}

	// Wake up the worker
	s.poke()
}

// GracePeriodState returns the current grace period status for the API.
func (s *DeletionService) GracePeriodState() (active bool, remainingSeconds int, queueSize int) {
	s.queuedMu.Lock()
	queueSize = len(s.queuedItems)
	s.queuedMu.Unlock()

	active = s.graceActive.Load()
	if active {
		s.graceTimerMu.Lock()
		remaining := time.Until(s.graceDeadline)
		s.graceTimerMu.Unlock()
		if remaining > 0 {
			remainingSeconds = int(remaining.Seconds()) + 1 // round up
		}
	}
	return active, remainingSeconds, queueSize
}

// getGraceDelay reads the configured grace period from preferences.
// The route handler validates the range (10-300). Here we accept any positive
// value to support fast tests without artificial minimums.
func (s *DeletionService) getGraceDelay() time.Duration {
	if s.testGraceDelay != nil {
		return *s.testGraceDelay
	}
	if s.settings == nil {
		return 30 * time.Second
	}
	prefs, err := s.settings.GetPreferences()
	if err != nil {
		return 30 * time.Second
	}
	delay := prefs.DeletionQueueDelaySeconds
	if delay <= 0 {
		delay = 30
	}
	return time.Duration(delay) * time.Second
}

// resetGracePeriod starts or resets the grace period timer.
// The graceActive flag is set BEFORE the timer is created (under the same
// lock) to prevent a race where a very short timer fires before
// graceActive is set to true, causing subsequent Store(true) to overwrite
// the timer callback's Store(false) and leave grace permanently active.
func (s *DeletionService) resetGracePeriod(queueSize int) {
	delay := s.getGraceDelay()

	s.graceTimerMu.Lock()
	if s.graceTimer != nil {
		s.graceTimer.Stop()
	}
	s.graceActive.Store(true)
	s.graceTimer = time.AfterFunc(delay, func() {
		s.graceActive.Store(false)
		// Publish grace period expired event
		s.queuedMu.Lock()
		qs := len(s.queuedItems)
		s.queuedMu.Unlock()
		s.bus.Publish(events.DeletionGracePeriodEvent{
			RemainingSeconds: 0,
			QueueSize:        qs,
			Active:           false,
		})
		s.poke() // wake up worker to start draining
	})
	s.graceDeadline = time.Now().Add(delay)
	s.graceTimerMu.Unlock()

	// Publish grace period started/reset event
	s.bus.Publish(events.DeletionGracePeriodEvent{
		RemainingSeconds: int(delay.Seconds()),
		QueueSize:        queueSize,
		Active:           true,
	})
}

// poke sends a non-blocking signal to the worker goroutine.
func (s *DeletionService) poke() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

// queueLen returns the number of queued items (internal).
func (s *DeletionService) queueLen() int {
	s.queuedMu.Lock()
	defer s.queuedMu.Unlock()
	return len(s.queuedItems)
}

// Busy reports whether media is waiting to be deleted or being deleted. Cancelled jobs
// do not count, unless it was too late to stop them.
func (s *DeletionService) Busy() bool {
	s.queuedMu.Lock()
	defer s.queuedMu.Unlock()
	if s.started != "" || slices.ContainsFunc(s.queuedItems, func(job deleteJob) bool { return !s.isJobCancelled(job) }) {
		return true
	}
	for _, job := range s.inFlight {
		if !s.isJobCancelled(job) {
			return true
		}
	}
	return false
}

// QueueLen returns the number of items currently waiting in the deletion queue.
// Exported for use by MetricsService to report accurate queue depth in the REST API.
func (s *DeletionService) QueueLen() int {
	return s.queueLen()
}

// dequeueJob pops the first job from the queued items slice.
func (s *DeletionService) dequeueJob() (deleteJob, bool) {
	s.queuedMu.Lock()
	defer s.queuedMu.Unlock()

	if len(s.queuedItems) == 0 {
		return deleteJob{}, false
	}

	job := s.queuedItems[0]
	s.queuedItems = s.queuedItems[1:]
	s.inFlight[job.key()] = job
	return job, true
}

// ---------------------------------------------------------------------------
// Cancellation skip-list
// ---------------------------------------------------------------------------

// cancelCause records why a job was cancelled. It decides what happens to the
// job's sunset hold, and whether the engine may queue the item again before the
// job is finished. If a job is cancelled more than once, the highest value counts.
type cancelCause int

const (
	// cancelRelease means the item should not be deleted now: deletions were
	// turned off, or its hold was rescheduled. The hold is kept and its claim
	// released.
	cancelRelease cancelCause = iota
	// cancelDismiss means the job is no longer valid, for example because the
	// queue was cleared or the mode changed. Its hold is removed.
	cancelDismiss
	// cancelItem means the user cancelled or snoozed this very item. Its hold is
	// removed, and an engine run that already picked it cannot queue it again.
	cancelItem
)

// markJob records that a job was cancelled. The caller must hold queuedMu.
func (s *DeletionService) markJob(key string, cause cancelCause) {
	if previous, ok := s.cancelled.Load(key); ok {
		if p, _ := previous.(cancelCause); p >= cause {
			return
		}
	}
	s.cancelled.Store(key, cause)
}

// cancelCauseOf reports whether and why a job was cancelled.
func (s *DeletionService) cancelCauseOf(job deleteJob) (cancelCause, bool) {
	value, ok := s.cancelled.Load(job.key())
	cause, _ := value.(cancelCause)
	return cause, ok
}

// CancelDeletion marks a queued or in-flight item for cancellation and removes
// its sunset hold. When processJob encounters the item it will skip the actual
// deletion and log the cancellation instead. Returns true if the item was found
// in the queued items tracking slice or among jobs already dequeued but not yet
// finished (the rate-limiter wait between dequeue and processJob).
//
// Also resets the grace period timer if not currently processing, since
// the queue was mutated.
func (s *DeletionService) CancelDeletion(diskGroupID *uint, integrationID uint, externalID string) bool {
	job, found := s.markCancelled(diskGroupID, integrationID, externalID)
	if found {
		s.dismissHolds(job)
	}
	return found
}

// markCancelled is CancelDeletion without removing the sunset hold.
func (s *DeletionService) markCancelled(diskGroupID *uint, integrationID uint, externalID string) (deleteJob, bool) {
	key := db.HoldKey(diskGroupID, integrationID, externalID)

	// Check whether the item exists in the tracking slice or is in-flight.
	s.queuedMu.Lock()
	var job deleteJob
	found := false
	for _, item := range s.queuedItems {
		if item.key() == key {
			job, found = item, true
			break
		}
	}
	if !found {
		job, found = s.inFlight[key]
	}
	queueSize := len(s.queuedItems)
	if found {
		s.markJob(key, cancelItem)
	}
	s.queuedMu.Unlock()

	if !found {
		return deleteJob{}, false
	}

	// Reset grace period on queue mutation if not processing
	if !s.processing.Load() && queueSize > 0 {
		s.resetGracePeriod(queueSize)
	}

	return job, true
}

// CancelForHold cancels the queued or in-flight job of a sunset hold that the
// caller has already removed.
func (s *DeletionService) CancelForHold(holdID uint) {
	s.queuedMu.Lock()
	defer s.queuedMu.Unlock()
	for _, job := range s.queuedItems {
		if job.SunsetQueueItemID == holdID {
			s.markJob(job.key(), cancelDismiss)
		}
	}
	for key, job := range s.inFlight {
		if job.SunsetQueueItemID == holdID {
			s.markJob(key, cancelDismiss)
		}
	}
}

// PostponeForHold cancels the queued or in-flight job of a sunset hold but keeps
// the hold. It returns false if the deletion has already started and can no
// longer be stopped. The caller must release the hold's claim first, which also
// stops a job that is still being handed over.
func (s *DeletionService) PostponeForHold(holdID uint) bool {
	s.queuedMu.Lock()
	defer s.queuedMu.Unlock()
	if s.startedHold == holdID {
		return false
	}
	for _, job := range s.queuedItems {
		if job.SunsetQueueItemID == holdID {
			s.markJob(job.key(), cancelRelease)
		}
	}
	for key, job := range s.inFlight {
		if job.SunsetQueueItemID == holdID {
			s.markJob(key, cancelRelease)
		}
	}
	return true
}

// beginDeletion is the last point at which a job can be cancelled. It returns
// false if that happened.
func (s *DeletionService) beginDeletion(job deleteJob) bool {
	s.queuedMu.Lock()
	defer s.queuedMu.Unlock()
	if s.isJobCancelled(job) {
		return false
	}
	s.started, s.startedHold = job.key(), job.SunsetQueueItemID
	return true
}

// dismissHolds removes the sunset holds of cancelled jobs and restores their
// labels and posters. Holds that are already gone are skipped.
func (s *DeletionService) dismissHolds(jobs ...deleteJob) {
	var ids []uint
	for _, job := range jobs {
		if job.SunsetQueueItemID != 0 {
			ids = append(ids, job.SunsetQueueItemID)
		}
	}
	if len(ids) == 0 || s.sunsetCleaner == nil {
		return
	}
	if err := s.sunsetCleaner.CancelHolds(ids); err != nil {
		slog.Error("Failed to remove sunset holds of cancelled deletions",
			"component", "services", "sunsetItemIDs", ids, "error", err)
	}
}

// settle releases what a job that did not delete its media was made from: its sunset
// hold and its approval. Every such job must end with it, or the item is stuck. Only
// on shutdown, approvals are left to RecoverOrphans.
func (s *DeletionService) settle(job deleteJob) {
	s.settleHold(job)
	s.returnApproval(job)
}

// returnApproval makes the approval of a job pending again.
func (s *DeletionService) returnApproval(job deleteJob) {
	if job.ApprovalEntryID == 0 || s.approvalReturner == nil {
		return
	}
	if err := s.approvalReturner.ReturnToPending(job.ApprovalEntryID); err != nil {
		slog.Error("Failed to return an item to the approval queue",
			"component", "services", "entryID", job.ApprovalEntryID, "error", err)
	}
}

// settleHold ends the claim on the sunset hold of a job that did not delete its
// media. The sunset scan skips claimed holds, so a hold left claimed is stuck.
func (s *DeletionService) settleHold(job deleteJob) {
	cause, _ := s.cancelCauseOf(job)
	s.settleHoldAs(job, cause)
}

// settleHoldAs is settleHold for a job whose cancellation mark may be gone. A job
// that was not cancelled is settled as cancelRelease.
func (s *DeletionService) settleHoldAs(job deleteJob, cause cancelCause) {
	if job.SunsetQueueItemID == 0 || s.sunsetCleaner == nil {
		return
	}
	if cause != cancelRelease {
		s.dismissHolds(job)
		return
	}
	if err := s.sunsetCleaner.UnclaimExpired(job.SunsetQueueItemID); err != nil {
		slog.Error("Failed to release sunset hold",
			"component", "services", "media", job.Item.Title,
			"sunsetItemID", job.SunsetQueueItemID, "error", err)
	}
}

// IsCancelled checks whether a given item has been marked for cancellation.
func (s *DeletionService) IsCancelled(diskGroupID *uint, integrationID uint, externalID string) bool {
	_, ok := s.cancelled.Load(db.HoldKey(diskGroupID, integrationID, externalID))
	return ok
}

// isJobCancelled is IsCancelled for a job the worker already holds.
func (s *DeletionService) isJobCancelled(job deleteJob) bool {
	_, ok := s.cancelled.Load(job.key())
	return ok
}

// clearInFlight removes a job from the in-flight map once processJob finishes.
// Its cancellation goes too: one that arrived too late to stop this job must not
// cancel the item's next deletion.
func (s *DeletionService) clearInFlight(job deleteJob) {
	s.queuedMu.Lock()
	delete(s.inFlight, job.key())
	s.cancelled.Delete(job.key())
	s.started, s.startedHold = "", 0
	s.queuedMu.Unlock()
}

// ClearQueue cancels all items currently in the deletion queue, including
// jobs already dequeued but not yet finished, and removes their sunset holds.
// Returns the number of items cancelled.
func (s *DeletionService) ClearQueue() int {
	jobs := s.cancelAll(cancelDismiss)
	s.dismissHolds(jobs...)
	return len(jobs)
}

// ReleaseQueue empties the deletion queue because deletions were turned off.
// Unlike ClearQueue it keeps sunset holds, so they are retried when deletions
// are turned on again. Returns the number of items cancelled.
func (s *DeletionService) ReleaseQueue() int {
	return len(s.cancelAll(cancelRelease))
}

// cancelAll marks every queued and in-flight job as cancelled and wakes the
// worker to finish them.
func (s *DeletionService) cancelAll(cause cancelCause) []deleteJob {
	s.queuedMu.Lock()
	jobs := slices.Clone(s.queuedItems)
	for _, job := range s.inFlight {
		jobs = append(jobs, job)
	}
	for _, job := range jobs {
		s.markJob(job.key(), cause)
	}
	s.queuedMu.Unlock()

	// Stop the grace timer since there's nothing to delete
	s.graceTimerMu.Lock()
	if s.graceTimer != nil {
		s.graceTimer.Stop()
		s.graceTimer = nil
	}
	s.graceTimerMu.Unlock()
	s.graceActive.Store(false)

	// An item queued in the meantime still gets its full grace period.
	s.queuedMu.Lock()
	queueSize := len(s.queuedItems)
	added := slices.ContainsFunc(s.queuedItems, func(job deleteJob) bool { return !s.isJobCancelled(job) })
	s.queuedMu.Unlock()
	if added && !s.processing.Load() {
		s.resetGracePeriod(queueSize)
		return jobs
	}

	// Publish grace period deactivation
	s.bus.Publish(events.DeletionGracePeriodEvent{
		RemainingSeconds: 0,
		QueueSize:        0,
		Active:           false,
	})

	// Cancelled jobs would otherwise stay queued until the next enqueue, and
	// block their items from being queued again.
	s.poke()

	return jobs
}

// ClearQueueForDiskGroup cancels all queued items associated with a specific
// disk group. Used when a disk group's mode changes to invalidate items queued
// under assumptions of the previous mode. Returns the number of items cancelled.
func (s *DeletionService) ClearQueueForDiskGroup(diskGroupID uint) int {
	s.queuedMu.Lock()
	var count int
	for _, job := range s.queuedItems {
		if job.DiskGroupID != nil && *job.DiskGroupID == diskGroupID {
			s.markJob(job.key(), cancelDismiss)
			count++
		}
	}
	for _, job := range s.inFlight {
		if job.DiskGroupID != nil && *job.DiskGroupID == diskGroupID {
			s.markJob(job.key(), cancelDismiss)
			count++
		}
	}
	s.queuedMu.Unlock()
	return count
}

// ---------------------------------------------------------------------------
// Queued items tracking
// ---------------------------------------------------------------------------

// FindQueuedItem returns the summary of a queued item by hold identity,
// or nil if not found. Used by the snooze endpoint to look up display details.
func (s *DeletionService) FindQueuedItem(diskGroupID *uint, integrationID uint, externalID string) *DeleteJobSummary {
	key := db.HoldKey(diskGroupID, integrationID, externalID)
	s.queuedMu.Lock()
	defer s.queuedMu.Unlock()

	for _, job := range s.queuedItems {
		if job.key() == key {
			return jobSummary(job)
		}
	}
	if job, ok := s.inFlight[key]; ok {
		return jobSummary(job)
	}
	return nil
}

// FindQueuedByTitle returns the only queued item with a title and type. It serves
// API clients that do not send the hold identity yet, and never picks one of
// several matches: that is ErrDeletionAmbiguous.
func (s *DeletionService) FindQueuedByTitle(mediaName, mediaType string) (*DeleteJobSummary, error) {
	s.queuedMu.Lock()
	defer s.queuedMu.Unlock()

	matches := make(map[string]deleteJob)
	for _, job := range s.queuedItems {
		if job.Item.Title == mediaName && string(job.Item.Type) == mediaType {
			matches[job.key()] = job
		}
	}
	for key, job := range s.inFlight {
		if job.Item.Title == mediaName && string(job.Item.Type) == mediaType {
			matches[key] = job
		}
	}
	if len(matches) > 1 {
		return nil, ErrDeletionAmbiguous
	}
	for _, job := range matches {
		return jobSummary(job), nil
	}
	return nil, ErrDeletionNotQueued
}

func jobSummary(job deleteJob) *DeleteJobSummary {
	return &DeleteJobSummary{
		MediaName:       job.Item.Title,
		MediaType:       string(job.Item.Type),
		SizeBytes:       job.Item.SizeBytes,
		IntegrationID:   job.Item.IntegrationID,
		ExternalID:      job.Item.ExternalID,
		Score:           job.Score,
		PosterURL:       job.Item.PosterURL,
		CollectionGroup: job.CollectionGroup,
		DiskGroupID:     job.DiskGroupID,
	}
}

// ListQueuedItems returns a snapshot copy of the items currently waiting in
// the deletion queue. The returned slice is safe to mutate.
func (s *DeletionService) ListQueuedItems() []DeleteJobSummary {
	s.queuedMu.Lock()
	defer s.queuedMu.Unlock()

	out := make([]DeleteJobSummary, 0, len(s.queuedItems))
	for _, job := range s.queuedItems {
		out = append(out, *jobSummary(job))
	}
	return out
}
