package deletion

import (
	"errors"
	"log/slog"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
)

// stuckJob is a job whose app was asked to delete the files, but did not confirm it.
type stuckJob struct {
	job      deleteJob
	intentID uint
}

// pauseForStuck pauses the disk group of a job whose result is unknown, and drops what
// the engine still wants to delete there. Sunset holds are kept.
func (s *DeletionService) pauseForStuck(job deleteJob, intentID uint, err error) {
	slog.Error("Deletion was not confirmed", "component", "services", "media", job.Item.Title, "error", err)

	entry := db.StuckDeletion{
		DiskGroupID:   *job.DiskGroupID,
		IntegrationID: job.Item.IntegrationID,
		ExternalID:    job.Item.ExternalID,
		MediaType:     string(job.Item.Type),
		MediaName:     job.Item.Title,
	}
	id := s.diskGroupsFull.PauseForStuckDeletion(entry)

	s.queuedMu.Lock()
	defer s.queuedMu.Unlock()
	s.stuck[id] = stuckJob{job, intentID}
	for _, queued := range s.queuedItems {
		if queued.Trigger == db.TriggerEngine && queued.DiskGroupID != nil && *queued.DiskGroupID == *job.DiskGroupID {
			s.markJob(queued.key(), cancelRelease)
		}
	}
}

// CheckStuck looks whether the files of unconfirmed deletions are gone by now, and
// ends the pause of their disk groups. Call it at the start of a run, when no deletion
// is running.
func (s *DeletionService) CheckStuck() {
	entries := s.diskGroupsFull.ListStuckDeletions()

	s.queuedMu.Lock()
	jobs := s.stuck
	s.stuck = make(map[uint]stuckJob, len(entries))
	for _, entry := range entries {
		s.stuck[entry.ID] = jobs[entry.ID]
	}
	s.queuedMu.Unlock()

	// The user ended the others, so nobody waits for their result anymore.
	for id, stuck := range jobs {
		if _, waiting := s.stuck[id]; !waiting {
			s.returnApproval(stuck.job)
		}
	}

	for _, entry := range entries {
		client, err := s.clients.GetDeleter(entry.IntegrationID)
		switch {
		case errors.Is(err, ErrIntegrationNotFound):
			// Nobody can check it anymore.
		case err != nil:
			slog.Error("Failed to load the app of an unconfirmed deletion", "component", "services",
				"media", entry.MediaName, "error", err)
			continue
		case filesAreGone(client, entry):
			s.finishStuck(jobs[entry.ID])
		default:
			continue
		}
		s.diskGroupsFull.EndStuckDeletion(entry)
	}
}

func filesAreGone(client integrations.MediaDeleter, entry db.StuckDeletion) bool {
	checker, ok := client.(integrations.DeletionChecker)
	if !ok {
		return false
	}
	left, err := checker.FilesLeft(integrations.MediaItem{
		ExternalID: entry.ExternalID, IntegrationID: entry.IntegrationID, Type: integrations.MediaType(entry.MediaType), Title: entry.MediaName,
	})
	if err != nil {
		slog.Error("Failed to check an unconfirmed deletion", "component", "services", "media", entry.MediaName, "error", err)
		return false
	}
	if left > 0 {
		slog.Warn("Cleanup stays paused, because the app still has files of an item it was asked to delete",
			"component", "services", "diskGroupID", entry.DiskGroupID, "media", entry.MediaName, "filesLeft", left)
	}
	return left == 0
}

// finishStuck completes a deletion whose files are gone: it removes the item from its
// app and records the deletion.
func (s *DeletionService) finishStuck(stuck stuckJob) {
	err := stuck.job.Client.DeleteMediaItem(stuck.job.Item, s.deleteOptions(stuck.job))
	switch {
	case errors.Is(err, integrations.ErrItemNotRemoved):
		s.reportNotRemoved(stuck.job, err)
	case err != nil:
		// The files are gone in any case. The user may have removed the item.
		slog.Warn("Could not remove an item after its deletion", "component", "services",
			"media", stuck.job.Item.Title, "error", err)
	}
	s.completeDeletion(stuck.job, stuck.intentID)
}
