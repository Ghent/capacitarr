package services

import (
	"fmt"
	"log/slog"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/engine"
	"capacitarr/internal/events"
	"capacitarr/internal/integrations"
)

// SunsetCheck is what an engine run knows about the items on a disk.
type SunsetCheck struct {
	Items    []engine.EvaluatedItem // Every item on the disk, including shows that have seasons
	Snoozed  map[string]bool        // By db.ItemKey
	Complete bool                   // False if an integration did not answer, so scores and rules may be wrong
}

// SunsetReview is the result of Review.
type SunsetReview struct {
	Freed  int64         // Size of the items that were queued for deletion
	Queued int           // Their number
	Saved  int           // Number of items that are not deleted anymore
	Keep   map[uint]bool // IDs of the holds that must not be deleted in this run
}

// holdState is what a run found out about one hold.
type holdState struct {
	found     bool // Still on the disk
	protected bool // By a rule
	snoozed   bool
	score     float64
}

// Review compares the holds of a disk group with the current library. Much can change
// during a countdown, or while Capacitarr is not running, so nothing is deleted only
// because it qualified back then.
//
// A hold whose countdown is over is queued for deletion. It becomes "saved" instead if
// a rule protects the item by now, or if its score dropped to half or less. With
// rescoring turned on, holds that are still counting down are saved too. A hold stays
// as it is if its item is snoozed or cannot be found, or if data is missing.
func (s *SunsetService) Review(diskGroupID uint, check SunsetCheck, deps SunsetDeps) (SunsetReview, error) {
	review := SunsetReview{Keep: make(map[uint]bool)}
	var holds []db.SunsetQueueItem
	if err := s.db.Where("disk_group_id = ? AND expired_at IS NULL AND status = ?", diskGroupID, db.SunsetStatusPending).
		Order("score DESC").Find(&holds).Error; err != nil {
		return review, fmt.Errorf("list sunset items: %w", err)
	}
	if len(holds) == 0 {
		return review, nil
	}
	prefs, err := deps.Settings.GetPreferences()
	if err != nil {
		return review, fmt.Errorf("load preferences: %w", err)
	}

	states := holdStates(holds, check)
	now := time.Now().UTC()
	for _, hold := range holds {
		state := states[hold.ID]
		due := !hold.DeletionDate.After(now)
		dropped := hold.Score > 0 && state.score <= hold.Score*0.5
		review.Keep[hold.ID] = !state.found || state.protected || state.snoozed || dropped

		switch {
		case !check.Complete:
			if due {
				slog.Warn("Expired sunset item has to wait, because an integration does not answer",
					"component", "services", "mediaName", hold.MediaName)
			}
		case !state.found || state.snoozed:
			if due {
				slog.Info("Expired sunset item is not deleted now", "component", "services",
					"mediaName", hold.MediaName, "foundOnDisk", state.found, "snoozed", state.snoozed)
			}
		case (state.protected || dropped) && (due || prefs.SunsetRescoreEnabled):
			reason := fmt.Sprintf("Score dropped from %.1f to %.1f due to recent activity", hold.Score, state.score)
			if state.protected {
				reason = "Protected by a rule"
			}
			if s.save(hold, state.score, reason, prefs, deps) {
				review.Saved++
			}
		case due:
			if s.processExpiredItem(hold, deps) {
				review.Freed += hold.SizeBytes
				review.Queued++
			}
		}
	}
	return review, nil
}

// holdStates looks up the items of holds. The members of a collection are deleted
// together, so if one is protected or snoozed all of them are, and the highest score
// counts for all.
func holdStates(holds []db.SunsetQueueItem, check SunsetCheck) map[uint]holdState {
	items := make(map[string]holdState, len(check.Items))
	for _, ev := range check.Items {
		key := db.ItemKey(ev.Item.IntegrationID, ev.Item.ExternalID)
		items[key] = holdState{found: true, protected: ev.IsProtected, snoozed: check.Snoozed[key], score: ev.Score}
	}
	// Deleting a show deletes its seasons.
	for _, ev := range check.Items {
		if ev.Item.Type != integrations.MediaTypeSeason {
			continue
		}
		showKey := db.ItemKey(ev.Item.IntegrationID, ev.Item.ShowExternalID)
		if show, ok := items[showKey]; ok {
			season := items[db.ItemKey(ev.Item.IntegrationID, ev.Item.ExternalID)]
			show.protected = show.protected || season.protected
			show.snoozed = show.snoozed || season.snoozed
			items[showKey] = show
		}
	}

	collections := make(map[string]holdState)
	for _, hold := range holds {
		state, c := items[db.ItemKey(hold.IntegrationID, hold.ExternalID)], collections[hold.CollectionGroup]
		collections[hold.CollectionGroup] = holdState{
			protected: c.protected || state.protected,
			snoozed:   c.snoozed || state.snoozed,
			score:     max(c.score, state.score),
		}
	}
	states := make(map[uint]holdState, len(holds))
	for _, hold := range holds {
		state := items[db.ItemKey(hold.IntegrationID, hold.ExternalID)]
		if hold.CollectionGroup != "" {
			c := collections[hold.CollectionGroup]
			state.protected, state.snoozed, state.score = c.protected, c.snoozed, c.score
		}
		states[hold.ID] = state
	}
	return states
}

// save ends the countdown of a hold without deleting its item. The item is shown as
// saved until CleanupSaved removes the hold. It returns false if that failed.
func (s *SunsetService) save(item db.SunsetQueueItem, newScore float64, reason string, prefs db.PreferenceSet, deps SunsetDeps) bool {
	// Without this write the hold still leads to a deletion, so it must not be shown
	// as saved. The next run tries again.
	if err := s.db.Model(&item).Updates(map[string]any{
		"status":       db.SunsetStatusSaved,
		"saved_at":     time.Now().UTC(),
		"saved_score":  newScore,
		"saved_reason": reason,
	}).Error; err != nil {
		slog.Error("Failed to save sunset item",
			"component", "services", "mediaName", item.MediaName, "error", err)
		return false
	}

	if item.LabelApplied && deps.Registry != nil {
		s.removeLabel(item, prefs.SunsetLabel, deps.Registry, deps.Mapping)
		s.applyLabel(item, prefs.SavedLabel, deps.Registry, deps.Mapping)
	}
	if item.PosterOverlayActive && deps.PosterOverlay != nil && deps.Registry != nil {
		if err := deps.PosterOverlay.UpdateSavedOverlay(item, PosterDeps{Registry: deps.Registry, Mapping: deps.Mapping}); err != nil {
			slog.Error("Failed to update poster with saved overlay",
				"component", "services", "mediaName", item.MediaName, "error", err)
		}
	}

	s.bus.Publish(events.SunsetSavedEvent{
		MediaName:     item.MediaName,
		MediaType:     item.MediaType,
		DiskGroupID:   item.DiskGroupID,
		OriginalScore: item.Score,
		NewScore:      newScore,
	})
	slog.Info("Sunset item saved", "component", "services", "mediaName", item.MediaName, "reason", reason,
		"originalScore", fmt.Sprintf("%.1f", item.Score), "newScore", fmt.Sprintf("%.1f", newScore))
	return true
}
