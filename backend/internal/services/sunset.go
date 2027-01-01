package services

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/events"
	"capacitarr/internal/integrations"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SunsetService manages the sunset queue lifecycle. Handles countdown tracking,
// cancellation, rescheduling, expiry processing, escalation, and label management.
// Does NOT perform deletions — hands items to DeletionService when countdowns expire.
//
// Follows the established service pattern: accepts *gorm.DB and *events.EventBus
// in constructor; registered on services.Registry as reg.Sunset.
type SunsetService struct {
	db  *gorm.DB
	bus *events.EventBus
}

// SunsetDeps holds service dependencies for label management and deletion handoff.
type SunsetDeps struct {
	Registry      *integrations.IntegrationRegistry
	Deletion      *DeletionService
	Engine        *EngineService
	Settings      SettingsReader
	PosterOverlay *PosterOverlayService // Optional: if set, posters are applied on create and restored on cancel
	Mapping       *MappingService       // Persistent TMDb→NativeID mapping
	RunStatsID    uint                  // The engine run that queues deletions
	Keep          map[uint]bool         // Holds that Escalate must not release, see Review
}

// NewSunsetService creates a new sunset queue service.
func NewSunsetService(database *gorm.DB, bus *events.EventBus) *SunsetService {
	return &SunsetService{db: database, bus: bus}
}

// QueueSunset creates a new sunset_queue entry with a deletion_date.
// Applies sunset label and poster overlay on create.
func (s *SunsetService) QueueSunset(item db.SunsetQueueItem, deps SunsetDeps) error {
	if err := s.db.Create(&item).Error; err != nil {
		return fmt.Errorf("create sunset queue item: %w", err)
	}

	if deps.Settings != nil {
		prefs, err := deps.Settings.GetPreferences()
		if err != nil {
			// The hold stays: its label and poster can be applied later.
			slog.Error("Failed to load preferences — sunset label and poster are not applied",
				"component", "services", "mediaName", item.MediaName, "error", err)
		} else {
			s.applyCreateComms(item, prefs, deps)
		}
	}

	daysRemaining := s.DaysRemaining(item)
	s.bus.Publish(events.SunsetCreatedEvent{
		MediaName:     item.MediaName,
		MediaType:     item.MediaType,
		DiskGroupID:   item.DiskGroupID,
		DaysRemaining: daysRemaining,
		DeletionDate:  item.DeletionDate.Format("2006-01-02"),
	})

	return nil
}

// BulkQueueSunset creates multiple sunset entries in a transaction.
// Applies labels and poster overlays on create.
func (s *SunsetService) BulkQueueSunset(items []db.SunsetQueueItem, deps SunsetDeps) (int, error) {
	if len(items) == 0 {
		return 0, nil
	}

	var prefs db.PreferenceSet
	if deps.Settings != nil {
		var err error
		prefs, err = deps.Settings.GetPreferences()
		if err != nil {
			return 0, fmt.Errorf("load preferences: %w", err)
		}
	}

	created := 0
	err := s.db.Transaction(func(tx *gorm.DB) error {
		for i := range items {
			if err := tx.Create(&items[i]).Error; err != nil {
				return fmt.Errorf("create item %d: %w", i, err)
			}
			created++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}

	// Apply labels and posters outside the transaction (media server
	// calls shouldn't block DB). Apply-fail leaves the hold; flags stay
	// false and daily cron retries.
	for i := range items {
		s.applyCreateComms(items[i], prefs, deps)
	}

	// Publish events
	for _, item := range items {
		s.bus.Publish(events.SunsetCreatedEvent{
			MediaName:     item.MediaName,
			MediaType:     item.MediaType,
			DiskGroupID:   item.DiskGroupID,
			DaysRemaining: s.DaysRemaining(item),
			DeletionDate:  item.DeletionDate.Format("2006-01-02"),
		})
	}

	return created, nil
}

// applyCreateComms applies sunset label + poster overlay on hold create.
// Failures are logged; the hold stays and flags remain retryable.
func (s *SunsetService) applyCreateComms(item db.SunsetQueueItem, prefs db.PreferenceSet, deps SunsetDeps) {
	if deps.Registry != nil && prefs.SunsetLabel != "" {
		if s.applyLabel(item, prefs.SunsetLabel, deps.Registry, deps.Mapping) {
			s.markLabelApplied(&item)
		}
	}
	s.applyCreatePoster(item, prefs, deps)
}

// markLabelApplied records that the media servers show the sunset label. A
// failure is only logged: the flag stays false, so RefreshLabels tries again.
func (s *SunsetService) markLabelApplied(item *db.SunsetQueueItem) bool {
	if err := s.db.Model(item).Update("label_applied", true).Error; err != nil {
		slog.Error("Failed to record the applied sunset label",
			"component", "services", "mediaName", item.MediaName, "error", err)
		return false
	}
	return true
}

func (s *SunsetService) applyCreatePoster(item db.SunsetQueueItem, prefs db.PreferenceSet, deps SunsetDeps) {
	if deps.PosterOverlay == nil || deps.Registry == nil {
		return
	}
	if prefs.PosterOverlayStyle == "" || prefs.PosterOverlayStyle == "off" {
		return
	}
	if err := deps.PosterOverlay.UpdateOverlay(item, s.DaysRemaining(item), prefs.PosterOverlayStyle, PosterDeps{
		Registry: deps.Registry,
		Mapping:  deps.Mapping,
	}); err != nil {
		slog.Error("Failed to apply poster overlay on sunset hold create",
			"component", "services", "mediaName", item.MediaName, "error", err)
	}
}

// Cancel removes a sunset item, restores its label and poster, and cancels its
// deletion if that is already queued. Publishes sunset_cancelled event.
func (s *SunsetService) Cancel(entryID uint, deps SunsetDeps) error {
	removed, err := s.removeHolds(deps, "id = ?", entryID)
	if err != nil {
		return fmt.Errorf("cancel sunset item %d: %w", entryID, err)
	}
	if len(removed) == 0 {
		return ErrSunsetNotFound
	}
	s.publishCancelled(removed)
	return nil
}

// CancelHolds is Cancel for several items. Items that are already gone are skipped.
func (s *SunsetService) CancelHolds(ids []uint, deps SunsetDeps) error {
	removed, err := s.removeHolds(deps, "id IN ?", ids)
	if err != nil {
		return fmt.Errorf("cancel sunset items: %w", err)
	}
	s.publishCancelled(removed)
	return nil
}

func (s *SunsetService) publishCancelled(items []db.SunsetQueueItem) {
	for _, item := range items {
		s.bus.Publish(events.SunsetCancelledEvent{
			MediaName:   item.MediaName,
			MediaType:   item.MediaType,
			DiskGroupID: item.DiskGroupID,
		})
	}
}

// removeHolds deletes the matching holds, cancels their queued deletions, and
// restores labels and posters. The rows go first: media servers can be slow, and
// neither the deletion worker nor a restart may act on a cancelled hold meanwhile.
// Restore failures are logged.
func (s *SunsetService) removeHolds(deps SunsetDeps, query string, args ...any) ([]db.SunsetQueueItem, error) {
	var items []db.SunsetQueueItem
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where(query, args...).Find(&items).Error; err != nil {
			return err
		}
		return tx.Where(query, args...).Delete(&db.SunsetQueueItem{}).Error
	})
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, nil
	}

	if deps.Deletion != nil {
		for _, item := range items {
			deps.Deletion.CancelForHold(item.ID)
		}
	}

	var label string
	if deps.Settings != nil {
		prefs, prefsErr := deps.Settings.GetPreferences()
		if prefsErr != nil {
			slog.Error("Failed to load preferences — sunset labels are not removed",
				"component", "services", "error", prefsErr)
		}
		label = prefs.SunsetLabel
	}
	for _, item := range items {
		if item.PosterOverlayActive && deps.PosterOverlay != nil && deps.Registry != nil {
			if err := deps.PosterOverlay.RestoreOriginal(item, PosterDeps{Registry: deps.Registry, Mapping: deps.Mapping}); err != nil {
				slog.Error("Failed to restore poster on sunset cancel",
					"component", "services", "mediaName", item.MediaName, "error", err)
			}
		}
		if item.LabelApplied && deps.Registry != nil && label != "" {
			s.removeLabel(item, label, deps.Registry, deps.Mapping)
		}
	}
	return items, nil
}

// ErrSunsetNotFound is returned when a sunset item to reschedule does not exist.
var ErrSunsetNotFound = errors.New("sunset item not found")

// ErrSunsetDeleting is returned when a sunset item cannot be rescheduled because
// its media is already being deleted.
var ErrSunsetDeleting = errors.New("sunset item is already being deleted")

// Reschedule updates the deletion_date for a sunset item. If the item is already
// queued for deletion, that deletion is cancelled and the item waits for the new
// date. Returns ErrSunsetDeleting if the deletion can no longer be stopped.
func (s *SunsetService) Reschedule(entryID uint, newDate time.Time, deps SunsetDeps) (*db.SunsetQueueItem, error) {
	var item db.SunsetQueueItem
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.First(&item, entryID).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrSunsetNotFound
		} else if err != nil {
			return fmt.Errorf("find sunset item %d: %w", entryID, err)
		}
		updates := map[string]any{"deletion_date": newDate}
		if item.ExpiredAt != nil {
			updates["expired_at"] = gorm.Expr("NULL")
			updates["status"] = db.SunsetStatusPending
		}
		if err := tx.Model(&db.SunsetQueueItem{}).Where("id = ?", entryID).Updates(updates).Error; err != nil {
			return fmt.Errorf("update sunset item %d: %w", entryID, err)
		}
		return tx.First(&item, entryID).Error
	})
	if err != nil {
		return nil, err
	}

	// After releasing the claim, so that no job can start in between. If the
	// deletion that is already running fails, the item keeps the new date.
	if deps.Deletion != nil && !deps.Deletion.PostponeForHold(entryID) {
		return nil, ErrSunsetDeleting
	}

	s.bus.Publish(events.SunsetRescheduledEvent{
		MediaName:        item.MediaName,
		MediaType:        item.MediaType,
		DiskGroupID:      item.DiskGroupID,
		NewDaysRemaining: s.DaysRemaining(item),
		NewDeletionDate:  newDate.Format("2006-01-02"),
	})

	return &item, nil
}

// ListForDiskGroup returns all sunset items for a given disk group.
func (s *SunsetService) ListForDiskGroup(diskGroupID uint) ([]db.SunsetQueueItem, error) {
	var items []db.SunsetQueueItem
	err := s.db.Where("disk_group_id = ?", diskGroupID).Order("deletion_date ASC").Find(&items).Error
	return items, err
}

// ListAll returns all sunset items across all disk groups, ordered by deletion_date.
func (s *SunsetService) ListAll() ([]db.SunsetQueueItem, error) {
	var items []db.SunsetQueueItem
	err := s.db.Order("deletion_date ASC").Find(&items).Error
	return items, err
}

// DaysRemaining calculates the countdown for a given sunset item.
// Returns 0 if the deletion date is in the past.
func (s *SunsetService) DaysRemaining(item db.SunsetQueueItem) int {
	remaining := int(time.Until(item.DeletionDate).Hours() / 24)
	if remaining < 0 {
		return 0
	}
	return remaining
}

// CleanupSaved removes saved items whose saved marker duration has expired.
// Restores original posters and removes saved labels. Called by the daily cron.
func (s *SunsetService) CleanupSaved(deps SunsetDeps) (int, error) {
	prefs, prefsErr := deps.Settings.GetPreferences()
	if prefsErr != nil {
		return 0, fmt.Errorf("load preferences for saved cleanup: %w", prefsErr)
	}

	cutoff := time.Now().UTC().AddDate(0, 0, -prefs.SavedDurationDays)

	var items []db.SunsetQueueItem
	if err := s.db.Where("status = ? AND saved_at IS NOT NULL AND saved_at <= ?", db.SunsetStatusSaved, cutoff).Find(&items).Error; err != nil {
		return 0, fmt.Errorf("list expired saved items: %w", err)
	}
	if len(items) == 0 {
		return 0, nil
	}

	cleaned := 0
	for _, item := range items {
		// Restore original poster
		if item.PosterOverlayActive && deps.PosterOverlay != nil && deps.Registry != nil {
			if err := deps.PosterOverlay.RestoreOriginal(item, PosterDeps{
				Registry: deps.Registry, Mapping: deps.Mapping,
			}); err != nil {
				slog.Error("Failed to restore poster during saved cleanup",
					"component", "services", "mediaName", item.MediaName, "error", err)
			}
		}

		// Remove saved label
		if item.LabelApplied && deps.Registry != nil {
			s.removeLabel(item, prefs.SavedLabel, deps.Registry, deps.Mapping)
		}

		// Hard-delete the record
		if err := s.db.Delete(&item).Error; err != nil {
			slog.Error("Failed to delete saved sunset item",
				"component", "services", "mediaName", item.MediaName, "error", err)
			continue
		}

		s.bus.Publish(events.SunsetSavedCleanedEvent{
			MediaName:   item.MediaName,
			MediaType:   item.MediaType,
			DiskGroupID: item.DiskGroupID,
		})
		cleaned++
	}

	return cleaned, nil
}

// SunsetRelease is the result of Escalate.
type SunsetRelease struct {
	Freed       int64 // Size of the items that were queued for deletion
	Queued      int   // Their number
	FailedBytes int64 // Size of the items that could not be queued
	Failed      int   // Their number
}

// Escalate force-expires sunset items for a disk group during threshold breach, except
// for those in deps.Keep.
// Processes expired first, then highest score, until their sizes reach targetBytes.
// Items that could not be queued count too: the next run tries them again, so if others
// went instead, more would be deleted than needed.
func (s *SunsetService) Escalate(diskGroupID uint, targetBytes int64, deps SunsetDeps) (SunsetRelease, error) {
	var release SunsetRelease

	// Already-expired items go first, then the rest, each by score. One query
	// loads both, so a failure cannot hide the expired items and release holds
	// that are still counting down. Items already handed off are skipped, and so are
	// saved ones.
	var items []db.SunsetQueueItem
	if err := s.db.Where("disk_group_id = ? AND expired_at IS NULL AND status = ?", diskGroupID, db.SunsetStatusPending).
		Order(clause.OrderBy{Expression: gorm.Expr("deletion_date <= ? DESC, score DESC", time.Now().UTC())}).
		Find(&items).Error; err != nil {
		return release, fmt.Errorf("list sunset items to escalate: %w", err)
	}

	for _, item := range items {
		if release.Freed+release.FailedBytes >= targetBytes {
			break
		}
		if deps.Keep[item.ID] {
			continue
		}
		if s.processExpiredItem(item, deps) {
			release.Freed += item.SizeBytes
			release.Queued++
		} else {
			release.FailedBytes += item.SizeBytes
			release.Failed++
		}
	}

	s.publishEscalationEvent(diskGroupID, release.Queued, release.Freed)
	return release, nil
}

// CancelAll cancels all sunset items (emergency button). Returns count removed.
func (s *SunsetService) CancelAll(deps SunsetDeps) (int, error) {
	removed, err := s.removeHolds(deps, "1 = 1")
	return len(removed), err
}

// CancelAllForDiskGroup cancels all sunset items for a specific disk group.
// Production Exit (leaving sunset) calls this via SunsetGroupExiter so labels
// and posters are restored and rows are deleted.
func (s *SunsetService) CancelAllForDiskGroup(diskGroupID uint, deps SunsetDeps) (int, error) {
	removed, err := s.removeHolds(deps, "disk_group_id = ?", diskGroupID)
	return len(removed), err
}

// RemoveCompleted hard-deletes a sunset queue item after a live delete.
// Comms stay on the hold until this point so a simulated delete can unclaim
// without stripping labels/posters.
func (s *SunsetService) RemoveCompleted(id uint) error {
	return s.db.Delete(&db.SunsetQueueItem{}, id).Error
}

// IsHeld reports whether the identity is already in this group's sunset queue.
func (s *SunsetService) IsHeld(diskGroupID, integrationID uint, externalID string) (bool, error) {
	var count int64
	if err := s.db.Model(&db.SunsetQueueItem{}).
		Where("disk_group_id = ? AND integration_id = ? AND external_id = ?", diskGroupID, integrationID, externalID).
		Count(&count).Error; err != nil {
		return false, fmt.Errorf("check for an existing sunset hold: %w", err)
	}
	return count > 0, nil
}

// QueueUserHold inserts a user-initiated sunset hold. No-op if the identity
// is already held. Returns created=true when a new row was written.
func (s *SunsetService) QueueUserHold(item db.SunsetQueueItem) (bool, error) {
	if item.DiskGroupID == 0 {
		return false, fmt.Errorf("sunset hold requires a disk group")
	}
	held, err := s.IsHeld(item.DiskGroupID, item.IntegrationID, item.ExternalID)
	if err != nil || held {
		return false, err
	}
	item.Trigger = db.TriggerUser
	if err := s.QueueSunset(item, SunsetDeps{}); err != nil {
		return false, err
	}
	return true, nil
}

// ListSunsettedKeys returns the items in the sunset queue of a disk group, by
// db.ItemKey. Held items will be deleted. Saved items stay, and are only shown until
// CleanupSaved removes them.
func (s *SunsetService) ListSunsettedKeys(diskGroupID uint) (held map[string]db.SunsetQueueItem, saved map[string]bool, err error) {
	var items []db.SunsetQueueItem
	if err := s.db.Select("integration_id, external_id, status, size_bytes").
		Where("disk_group_id = ?", diskGroupID).Find(&items).Error; err != nil {
		return nil, nil, fmt.Errorf("list sunset items: %w", err)
	}

	held, saved = make(map[string]db.SunsetQueueItem), make(map[string]bool)
	for _, item := range items {
		key := db.ItemKey(item.IntegrationID, item.ExternalID)
		if item.Status == db.SunsetStatusSaved {
			saved[key] = true
		} else {
			held[key] = item
		}
	}
	return held, saved, nil
}

// RefreshLabels re-applies the sunset label to all pending queue items that
// don't have labels yet (label_applied=false). Called via the API when label
// application previously failed (e.g., due to missing TMDb→NativeID mappings).
func (s *SunsetService) RefreshLabels(deps SunsetDeps) (int, error) {
	var items []db.SunsetQueueItem
	if err := s.db.Where("label_applied = ? AND status = ?", false, db.SunsetStatusPending).Find(&items).Error; err != nil {
		return 0, fmt.Errorf("list unlabeled items: %w", err)
	}
	if len(items) == 0 {
		return 0, nil
	}

	prefs, prefsErr := deps.Settings.GetPreferences()
	if prefsErr != nil {
		return 0, fmt.Errorf("load preferences for label refresh: %w", prefsErr)
	}

	applied := 0
	for i := range items {
		if s.applyLabel(items[i], prefs.SunsetLabel, deps.Registry, deps.Mapping) && s.markLabelApplied(&items[i]) {
			applied++
		}
	}

	if applied > 0 {
		slog.Info("Refreshed sunset labels", "component", "services",
			"applied", applied, "total", len(items))
	}
	return applied, nil
}

// MigrateLabel removes the old label and applies the new label across all
// queued items in all enabled media servers. Called from the settings save
// handler when the user changes SunsetLabel.
func (s *SunsetService) MigrateLabel(oldLabel, newLabel string, registry *integrations.IntegrationRegistry, mapping *MappingService) error {
	var items []db.SunsetQueueItem
	if err := s.db.Where("label_applied = ?", true).Find(&items).Error; err != nil {
		return fmt.Errorf("list labeled items: %w", err)
	}

	for _, item := range items {
		s.removeLabel(item, oldLabel, registry, mapping)
		s.applyLabel(item, newLabel, registry, mapping)
	}

	slog.Info("Migrated sunset labels", "component", "services",
		"oldLabel", oldLabel, "newLabel", newLabel, "items", len(items))
	return nil
}

// ─── Internal helpers ───────────────────────────────────────────────────────

// sunsetTMDbKey returns the TMDb key of a queued item, zero if it has none.
func sunsetTMDbKey(item db.SunsetQueueItem) integrations.TMDbKey {
	if item.TmdbID == nil {
		return integrations.TMDbKey{}
	}
	return integrations.TMDbKeyOf(integrations.MediaType(item.MediaType), *item.TmdbID)
}

// applyLabel applies the sunset label to an item across all LabelManager-capable
// media servers. Returns true if at least one media server succeeded.
// Errors are logged but not propagated (label is best-effort).
func (s *SunsetService) applyLabel(item db.SunsetQueueItem, label string, registry *integrations.IntegrationRegistry, mapping *MappingService) bool {
	key := sunsetTMDbKey(item)
	if registry == nil || key.IsZero() || mapping == nil {
		return false
	}
	anySuccess := false
	searchers := registry.NativeIDSearchers()
	for integrationID, mgr := range registry.LabelManagers() {
		nativeID, err := mapping.Resolve(key, integrationID)
		if err != nil {
			continue
		}
		if err := mgr.AddLabel(nativeID, label); err != nil {
			// Layer 1: 404 recovery — native ID may be stale
			if integrations.IsNotFoundError(err) {
				if searcher, ok := searchers[integrationID]; ok {
					if newID, reErr := mapping.InvalidateAndResolve(key, integrationID, item.MediaName, searcher); reErr == nil {
						if mgr.AddLabel(newID, label) == nil {
							anySuccess = true
							s.bus.Publish(events.SunsetLabelAppliedEvent{
								MediaName: item.MediaName, IntegrationID: integrationID, Label: label,
							})
							continue
						}
					}
				}
			}
			slog.Error("Failed to apply sunset label",
				"component", "services", "mediaName", item.MediaName,
				"integrationID", integrationID, "error", err)
			s.bus.Publish(events.SunsetLabelFailedEvent{
				MediaName: item.MediaName, IntegrationID: integrationID,
				Label: label, Error: err.Error(),
			})
			continue
		}
		anySuccess = true
		s.bus.Publish(events.SunsetLabelAppliedEvent{
			MediaName: item.MediaName, IntegrationID: integrationID, Label: label,
		})
	}
	return anySuccess
}

// removeLabel removes the sunset label from an item across all LabelManager-capable
// media servers.
func (s *SunsetService) removeLabel(item db.SunsetQueueItem, label string, registry *integrations.IntegrationRegistry, mapping *MappingService) {
	key := sunsetTMDbKey(item)
	if registry == nil || key.IsZero() || mapping == nil {
		return
	}
	searchers := registry.NativeIDSearchers()
	for integrationID, mgr := range registry.LabelManagers() {
		nativeID, err := mapping.Resolve(key, integrationID)
		if err != nil {
			continue
		}
		if err := mgr.RemoveLabel(nativeID, label); err != nil {
			// Layer 1: 404 recovery — native ID may be stale
			if integrations.IsNotFoundError(err) {
				if searcher, ok := searchers[integrationID]; ok {
					if newID, reErr := mapping.InvalidateAndResolve(key, integrationID, item.MediaName, searcher); reErr == nil {
						if mgr.RemoveLabel(newID, label) == nil {
							s.bus.Publish(events.SunsetLabelRemovedEvent{
								MediaName: item.MediaName, IntegrationID: integrationID, Label: label,
							})
							continue
						}
					}
				}
			}
			slog.Error("Failed to remove sunset label",
				"component", "services", "mediaName", item.MediaName,
				"integrationID", integrationID, "error", err)
			s.bus.Publish(events.SunsetLabelFailedEvent{
				MediaName: item.MediaName, IntegrationID: integrationID,
				Label: label, Error: err.Error(),
			})
			continue
		}
		s.bus.Publish(events.SunsetLabelRemovedEvent{
			MediaName: item.MediaName, IntegrationID: integrationID, Label: label,
		})
	}
}

// processExpiredItem handles a single expired/escalated item: claims expired_at,
// then queues for deletion. Comms (labels/posters) stay until a live delete
// succeeds. A dry run releases the claim (SunsetQueueCleaner), so the hold is not
// used up. The row stays until RemoveCompleted after a live delete.
//
// expired_at is claimed with a compare-and-swap (WHERE expired_at IS NULL)
// so that an item cannot be handed off twice.
// If deletion handoff fails after the claim, expired_at is cleared so the
// next cycle retries.
func (s *SunsetService) processExpiredItem(item db.SunsetQueueItem, deps SunsetDeps) bool {
	// Skip if already expired or saved
	if item.ExpiredAt != nil || item.Status == db.SunsetStatusSaved {
		return false
	}

	claimed, err := s.claimExpired(item.ID)
	if err != nil {
		slog.Error("Failed to claim sunset item for expiry",
			"component", "services", "mediaName", item.MediaName, "error", err)
		return false
	}
	if !claimed {
		return false
	}

	// Hand off to DeletionService intake layer — it handles client resolution,
	// config lookup, and factor parsing internally. Do not strip labels/posters
	// here: a simulated delete must keep them.
	if deps.Deletion == nil {
		slog.Warn("Skipping sunset item expiry — deletion service unavailable (will retry)",
			"component", "services", "mediaName", item.MediaName)
		if unclaimErr := s.UnclaimExpired(item.ID); unclaimErr != nil {
			slog.Error("Failed to clear sunset expired_at after skipped handoff",
				"component", "services", "mediaName", item.MediaName, "error", unclaimErr)
		}
		return false
	}

	if queueErr := deps.Deletion.QueueFromSunset(&item, deps.RunStatsID); queueErr != nil {
		if errors.Is(queueErr, ErrDeletionBusy) {
			slog.Info("Sunset item is still finishing an earlier deletion (will retry next cycle)",
				"component", "services", "mediaName", item.MediaName)
		} else {
			slog.Error("Failed to queue sunset item for deletion (will retry next cycle)",
				"component", "services", "mediaName", item.MediaName, "error", queueErr)
			s.bus.Publish(events.EngineErrorEvent{
				Error: fmt.Sprintf("sunset expiry queue failed for %q: %v", item.MediaName, queueErr),
			})
		}
		if unclaimErr := s.UnclaimExpired(item.ID); unclaimErr != nil {
			slog.Error("Failed to clear sunset expired_at after queue failure",
				"component", "services", "mediaName", item.MediaName, "error", unclaimErr)
		}
		return false
	}

	s.bus.Publish(events.SunsetExpiredEvent{
		MediaName:   item.MediaName,
		MediaType:   item.MediaType,
		DiskGroupID: item.DiskGroupID,
		SizeBytes:   item.SizeBytes,
	})

	return true
}

// claimExpired sets expired_at only if it is still NULL. Returns true when
// this caller won the handoff.
func (s *SunsetService) claimExpired(id uint) (bool, error) {
	now := time.Now().UTC()
	result := s.db.Model(&db.SunsetQueueItem{}).
		Where("id = ? AND expired_at IS NULL", id).
		Updates(map[string]any{
			"expired_at": now,
			"status":     db.SunsetStatusExpired,
		})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

// UnclaimExpired clears expired_at so a failed or simulated handoff can be
// retried. Satisfies deletion.SunsetQueueCleaner.
func (s *SunsetService) UnclaimExpired(id uint) error {
	return s.db.Model(&db.SunsetQueueItem{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"expired_at": gorm.Expr("NULL"),
			"status":     db.SunsetStatusPending,
		}).Error
}

// IsClaimed reports whether a hold exists and is handed to the DeletionService.
// Satisfies deletion.SunsetQueueCleaner.
func (s *SunsetService) IsClaimed(id uint) (bool, error) {
	var count int64
	err := s.db.Model(&db.SunsetQueueItem{}).
		Where("id = ? AND expired_at IS NOT NULL", id).
		Count(&count).Error
	return count > 0, err
}

// RecoverClaims releases holds that were still claimed when the app stopped. The
// deletion queue is only in memory, so nothing else would. Call it at startup,
// before anything can queue deletions.
//
// If the app stopped during or after the deletion itself, the media may be gone,
// or replaced by the time of a retry. Those holds are removed when the audit log
// says the deletion finished, and otherwise get a fresh countdown.
//
// All deletions are in the audit log with their app and ID. One of the same item from
// before the claim is another deletion. While a hold is claimed, the deletion queue
// takes no other job for its item.
func (s *SunsetService) RecoverClaims(sunsetDays int) (int, error) {
	var items []db.SunsetQueueItem
	if err := s.db.Where("expired_at IS NOT NULL").Find(&items).Error; err != nil {
		return 0, fmt.Errorf("list claimed sunset items: %w", err)
	}

	for i, item := range items {
		var attempts []db.AuditLogEntry
		if err := s.db.
			Where("disk_group_id = ? AND integration_id = ? AND external_id = ? AND action IN ?",
				item.DiskGroupID, item.IntegrationID, item.ExternalID,
				[]string{db.ActionDeleted, db.ActionPendingDelete, db.ActionFailed}).
			Order("id DESC").Limit(1).Find(&attempts).Error; err != nil {
			return i, fmt.Errorf("find deletion of sunset item %d: %w", item.ID, err)
		}
		attempted := len(attempts) > 0 && !attempts[0].CreatedAt.Before(*item.ExpiredAt)

		var err error
		switch {
		case attempted && attempts[0].Action == db.ActionDeleted:
			err = s.RemoveCompleted(item.ID)
		case attempted && attempts[0].Action == db.ActionPendingDelete:
			err = s.db.Model(&db.SunsetQueueItem{}).Where("id = ?", item.ID).
				Updates(map[string]any{
					"expired_at":    gorm.Expr("NULL"),
					"status":        db.SunsetStatusPending,
					"deletion_date": time.Now().UTC().AddDate(0, 0, sunsetDays),
				}).Error
		default:
			err = s.UnclaimExpired(item.ID)
		}
		if err != nil {
			return i, fmt.Errorf("release sunset item %d: %w", item.ID, err)
		}
	}
	return len(items), nil
}

// ErrInvalidSunsetConfig means that a disk group's sunset settings are not usable.
var ErrInvalidSunsetConfig = errors.New("invalid sunset configuration")

// ValidateSunsetConfig validates sunset-mode configuration on a disk group.
// Returns an error if the configuration is invalid:
//   - mode is "sunset" but sunsetPct is nil → must be explicitly configured
//   - mode is "sunset" and sunsetPct >= targetPct → ordering violated
//   - mode is "sunset" and sunsetPct >= thresholdPct → ordering violated
//
// This is called from the disk group update path to reject invalid configs
// at save-time rather than silently failing at engine evaluation time.
func ValidateSunsetConfig(mode string, sunsetPct *float64, targetPct, thresholdPct float64) error {
	if mode != db.ModeSunset {
		return nil
	}
	if sunsetPct == nil {
		return fmt.Errorf("%w: sunset mode requires a sunset threshold to be configured", ErrInvalidSunsetConfig)
	}
	if *sunsetPct >= targetPct {
		return fmt.Errorf("%w: sunset threshold (%.1f%%) must be less than target threshold (%.1f%%)", ErrInvalidSunsetConfig, *sunsetPct, targetPct)
	}
	if *sunsetPct >= thresholdPct {
		return fmt.Errorf("%w: sunset threshold (%.1f%%) must be less than critical threshold (%.1f%%)", ErrInvalidSunsetConfig, *sunsetPct, thresholdPct)
	}
	return nil
}

// publishEscalationEvent publishes the escalation summary.
func (s *SunsetService) publishEscalationEvent(diskGroupID uint, itemsExpired int, bytesFreed int64) {
	if itemsExpired > 0 {
		s.bus.Publish(events.SunsetEscalatedEvent{
			DiskGroupID:  diskGroupID,
			ItemsExpired: itemsExpired,
			BytesFreed:   bytesFreed,
		})
	}
}
