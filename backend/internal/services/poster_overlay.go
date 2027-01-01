package services

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/events"
	"capacitarr/internal/integrations"
	"capacitarr/internal/poster"

	"gorm.io/gorm"
)

// posterDownloadTimeout is the same as for requests to the apps and media servers. An
// engine run waits for the download, and no other run can start until then.
const posterDownloadTimeout = 30 * time.Second

// PosterOverlayService manages poster countdown overlays for sunset queue items.
// Downloads original posters, composites "Leaving in X days" banners, uploads
// modified posters, and restores originals on cancel/expire/escalation.
//
// Follows the established service pattern: accepts *gorm.DB and *events.EventBus.
type PosterOverlayService struct {
	db     *gorm.DB
	bus    *events.EventBus
	cache  *poster.Cache
	client *http.Client // Downloads the originals
}

// PosterDeps holds dependencies for poster overlay operations.
type PosterDeps struct {
	Registry *integrations.IntegrationRegistry
	Mapping  *MappingService // Persistent TMDb→NativeID mapping
}

// NewPosterOverlayService creates a new poster overlay service with a filesystem
// cache at the given directory (typically /config/posters/originals/).
func NewPosterOverlayService(database *gorm.DB, bus *events.EventBus, cacheDir string) (*PosterOverlayService, error) {
	cache, err := poster.NewCache(cacheDir)
	if err != nil {
		return nil, fmt.Errorf("init poster cache: %w", err)
	}
	return &PosterOverlayService{
		db: database, bus: bus, cache: cache,
		client: &http.Client{Timeout: posterDownloadTimeout},
	}, nil
}

// UpdateOverlay downloads the clean original poster from the canonical source
// (the *arr PosterURL, typically TMDb CDN), caches it, composites the countdown
// overlay, and uploads the result to all enabled media servers.
//
// The style parameter controls the overlay text: "countdown" shows exact days
// remaining, "simple" shows only "Leaving soon".
//
// The media server is WRITE-ONLY for posters — we never download from it.
// This prevents overlay stacking (downloading our own overlaid poster and
// overlaying again) and ensures the cached original is always clean.
func (s *PosterOverlayService) UpdateOverlay(item db.SunsetQueueItem, daysRemaining int, style string, deps PosterDeps) error {
	key := sunsetTMDbKey(item)
	if deps.Registry == nil || key.IsZero() {
		return nil
	}

	// ── Obtain the clean original poster ─────────────────────────────────
	cacheKey := canonicalPosterKey(key)
	originalData, found, cacheErr := s.cache.Get(cacheKey)
	if !found || cacheErr != nil {
		// Download from the canonical source (*arr PosterURL → TMDb CDN)
		if item.PosterURL == "" {
			slog.Error("No poster URL available for overlay — item has no PosterURL from *arr",
				"component", "services", "mediaName", item.MediaName)
			return nil
		}

		downloaded, dlErr := s.downloadPoster(item.PosterURL)
		if dlErr != nil {
			slog.Error("Failed to download canonical poster for overlay",
				"component", "services", "mediaName", item.MediaName,
				"url", item.PosterURL, "error", dlErr)
			return nil
		}

		if err := s.cache.Store(cacheKey, downloaded); err != nil {
			slog.Error("Failed to cache original poster",
				"component", "services", "mediaName", item.MediaName, "error", err)
			return nil
		}
		originalData = downloaded
	}

	// ── Compose overlay ──────────────────────────────────────────────────
	overlayData, composeErr := poster.ComposeOverlay(originalData, daysRemaining, style)
	if composeErr != nil {
		slog.Error("Failed to compose poster overlay",
			"component", "services", "mediaName", item.MediaName, "error", composeErr)
		return nil
	}

	// ── Upload to all media servers (write-only) ─────────────────────────
	managers := deps.Registry.PosterManagers()
	searchers := deps.Registry.NativeIDSearchers()
	for integrationID, mgr := range managers {
		nativeID, resolveErr := deps.Mapping.Resolve(key, integrationID)
		if resolveErr != nil {
			continue
		}

		if err := mgr.UploadPosterImage(nativeID, overlayData, "image/jpeg"); err != nil {
			// Layer 1: 404 recovery — native ID may be stale
			if integrations.IsNotFoundError(err) {
				if searcher, ok := searchers[integrationID]; ok {
					if newID, reErr := deps.Mapping.InvalidateAndResolve(key, integrationID, item.MediaName, searcher); reErr == nil {
						if retryErr := mgr.UploadPosterImage(newID, overlayData, "image/jpeg"); retryErr == nil {
							s.bus.Publish(events.PosterOverlayAppliedEvent{
								MediaName: item.MediaName, IntegrationID: integrationID,
								DaysRemaining: daysRemaining,
							})
							continue
						}
					}
				}
			}
			slog.Error("Failed to upload poster overlay",
				"component", "services", "mediaName", item.MediaName,
				"integrationID", integrationID, "error", err)
			s.bus.Publish(events.PosterOverlayFailedEvent{
				MediaName: item.MediaName, IntegrationID: integrationID,
				Error: fmt.Sprintf("upload: %v", err),
			})
			continue
		}

		s.bus.Publish(events.PosterOverlayAppliedEvent{
			MediaName: item.MediaName, IntegrationID: integrationID,
			DaysRemaining: daysRemaining,
		})
	}

	return s.setOverlayActive(item, true)
}

// RestoreOriginal restores the original poster from the canonical cache for all
// media servers. If no canonical cache exists, re-downloads from the *arr PosterURL.
// Falls back to the media server's native RestorePosterImage as a last resort.
func (s *PosterOverlayService) RestoreOriginal(item db.SunsetQueueItem, deps PosterDeps) error {
	key := sunsetTMDbKey(item)
	if deps.Registry == nil || key.IsZero() {
		return nil
	}

	// Get the clean original from canonical cache or re-download
	cacheKey := canonicalPosterKey(key)
	originalData, found, cacheErr := s.cache.Get(cacheKey)
	if !found || cacheErr != nil {
		// Try re-downloading from the *arr PosterURL
		if item.PosterURL != "" {
			downloaded, dlErr := s.downloadPoster(item.PosterURL)
			if dlErr == nil {
				originalData = downloaded
				found = true
			} else {
				slog.Error("Failed to re-download canonical poster for restore",
					"component", "services", "mediaName", item.MediaName, "error", dlErr)
			}
		}
	}

	managers := deps.Registry.PosterManagers()
	searchers := deps.Registry.NativeIDSearchers()
	for integrationID, mgr := range managers {
		nativeID, resolveErr := deps.Mapping.Resolve(key, integrationID)
		if resolveErr != nil {
			continue
		}

		if found && originalData != nil {
			// Upload the clean original back
			if err := mgr.UploadPosterImage(nativeID, originalData, "image/jpeg"); err != nil {
				// Layer 1: 404 recovery — native ID may be stale
				if integrations.IsNotFoundError(err) {
					if searcher, ok := searchers[integrationID]; ok {
						if newID, reErr := deps.Mapping.InvalidateAndResolve(key, integrationID, item.MediaName, searcher); reErr == nil {
							if mgr.UploadPosterImage(newID, originalData, "image/jpeg") == nil {
								s.bus.Publish(events.PosterOverlayRestoredEvent{
									MediaName: item.MediaName, IntegrationID: integrationID,
								})
								continue
							}
						}
					}
				}
				slog.Error("Failed to upload original poster for restore",
					"component", "services", "mediaName", item.MediaName,
					"integrationID", integrationID, "error", err)
				continue
			}
		} else {
			// Last resort: use the media server's native restore (unlocks poster)
			if restoreErr := mgr.RestorePosterImage(nativeID); restoreErr != nil {
				slog.Error("Failed to restore poster via media server native restore",
					"component", "services", "mediaName", item.MediaName,
					"integrationID", integrationID, "error", restoreErr)
			}
			continue
		}

		s.bus.Publish(events.PosterOverlayRestoredEvent{
			MediaName: item.MediaName, IntegrationID: integrationID,
		})
	}

	// Mark inactive first: while the flag is set, the restore is tried again and
	// needs the cached original.
	if err := s.setOverlayActive(item, false); err != nil {
		return err
	}
	_ = s.cache.Delete(cacheKey)
	return nil
}

// setOverlayActive records whether the media servers show an overlay for an item.
func (s *PosterOverlayService) setOverlayActive(item db.SunsetQueueItem, active bool) error {
	if err := s.db.Model(&item).Update("poster_overlay_active", active).Error; err != nil {
		return fmt.Errorf("record poster overlay state: %w", err)
	}
	return nil
}

// UpdateSavedOverlay replaces the countdown overlay with a green "Saved by popular
// demand" banner. Uses the canonical cached original — never downloads from the
// media server. Called when a sunset item is saved due to score drop.
func (s *PosterOverlayService) UpdateSavedOverlay(item db.SunsetQueueItem, deps PosterDeps) error {
	key := sunsetTMDbKey(item)
	if deps.Registry == nil || key.IsZero() {
		return nil
	}

	// Get the clean original from canonical cache or re-download
	cacheKey := canonicalPosterKey(key)
	originalData, found, cacheErr := s.cache.Get(cacheKey)
	if !found || cacheErr != nil {
		if item.PosterURL == "" {
			slog.Error("No poster URL available for saved overlay",
				"component", "services", "mediaName", item.MediaName)
			return nil
		}
		downloaded, dlErr := s.downloadPoster(item.PosterURL)
		if dlErr != nil {
			slog.Error("Failed to download canonical poster for saved overlay",
				"component", "services", "mediaName", item.MediaName, "error", dlErr)
			return nil
		}
		if err := s.cache.Store(cacheKey, downloaded); err != nil {
			slog.Error("Failed to cache original poster",
				"component", "services", "mediaName", item.MediaName, "error", err)
		}
		originalData = downloaded
	}

	savedOverlay, composeErr := poster.ComposeSavedOverlay(originalData)
	if composeErr != nil {
		slog.Error("Failed to compose saved poster overlay",
			"component", "services", "mediaName", item.MediaName, "error", composeErr)
		return nil
	}

	managers := deps.Registry.PosterManagers()
	searchers := deps.Registry.NativeIDSearchers()
	for integrationID, mgr := range managers {
		nativeID, resolveErr := deps.Mapping.Resolve(key, integrationID)
		if resolveErr != nil {
			continue
		}

		if uploadErr := mgr.UploadPosterImage(nativeID, savedOverlay, "image/jpeg"); uploadErr != nil {
			// Layer 1: 404 recovery — native ID may be stale
			if integrations.IsNotFoundError(uploadErr) {
				if searcher, ok := searchers[integrationID]; ok {
					if newID, reErr := deps.Mapping.InvalidateAndResolve(key, integrationID, item.MediaName, searcher); reErr == nil {
						if mgr.UploadPosterImage(newID, savedOverlay, "image/jpeg") == nil {
							continue
						}
					}
				}
			}
			slog.Error("Failed to upload saved poster overlay",
				"component", "services", "mediaName", item.MediaName,
				"integrationID", integrationID, "error", uploadErr)
			continue
		}
	}
	return nil
}

// UpdateAll updates poster overlays for all sunset queue items.
// Called by the daily cron job and the force-refresh route.
// The style parameter controls the overlay text (see UpdateOverlay).
// Returns the number of items successfully updated.
func (s *PosterOverlayService) UpdateAll(sunset *SunsetService, style string, deps PosterDeps) (int, error) {
	items, err := sunset.ListAll()
	if err != nil {
		return 0, fmt.Errorf("list sunset items: %w", err)
	}

	updated := 0
	for _, item := range items {
		if item.Status == db.SunsetStatusSaved {
			if err := s.UpdateSavedOverlay(item, deps); err != nil {
				slog.Error("Failed to update saved poster overlay",
					"component", "services", "mediaName", item.MediaName, "error", err)
				continue
			}
		} else {
			daysRemaining := sunset.DaysRemaining(item)
			if err := s.UpdateOverlay(item, daysRemaining, style, deps); err != nil {
				slog.Error("Failed to update poster overlay",
					"component", "services", "mediaName", item.MediaName, "error", err)
				continue
			}
		}
		updated++
	}

	if updated > 0 {
		slog.Info("Updated poster overlays", "component", "services", "count", updated)
	}
	return updated, nil
}

// RestoreAll restores original posters for all sunset queue items that have
// active overlays. Emergency button.
func (s *PosterOverlayService) RestoreAll(_ *SunsetService, deps PosterDeps) (int, error) {
	var items []db.SunsetQueueItem
	if err := s.db.Where("poster_overlay_active = ?", true).Find(&items).Error; err != nil {
		return 0, fmt.Errorf("list items with active overlays: %w", err)
	}

	restored := 0
	for _, item := range items {
		if err := s.RestoreOriginal(item, deps); err != nil {
			slog.Error("Failed to restore poster",
				"component", "services", "mediaName", item.MediaName, "error", err)
			continue
		}
		restored++
	}
	return restored, nil
}

// ValidateCache checks that the originals of all items with an active poster
// overlay are cached and logs a warning for missing ones.
// Called at startup — does not require the integration registry.
func (s *PosterOverlayService) ValidateCache() {
	var items []db.SunsetQueueItem
	if err := s.db.Where("poster_overlay_active = ?", true).Find(&items).Error; err != nil {
		slog.Error("Failed to query items for poster cache validation",
			"component", "services", "error", err)
		return
	}

	if len(items) == 0 {
		return
	}
	s.renameUntypedOriginals(items)

	missing := 0
	for _, item := range items {
		key := sunsetTMDbKey(item)
		if key.IsZero() || s.cache.Has(canonicalPosterKey(key)) {
			continue
		}
		missing++
		slog.Warn("Poster cache missing for item with active overlay",
			"component", "services", "mediaName", item.MediaName,
			"tmdb", key, "cacheDir", s.cache.Dir())
	}

	if missing > 0 {
		slog.Warn("Poster cache validation complete — missing originals detected",
			"component", "services", "activeOverlays", len(items), "missingCache", missing,
			"action", "Use 'Restore All Posters' in settings to re-download originals")
	} else {
		slog.Info("Poster cache validation passed",
			"component", "services", "activeOverlays", len(items))
	}
}

// renameUntypedOriginals gives originals cached by v4.1.0 and earlier their current
// name. The old name had only the TMDb ID, so a movie and a show could share it. Such
// a file may show either of them: it is deleted, and the originals are downloaded again.
func (s *PosterOverlayService) renameUntypedOriginals(items []db.SunsetQueueItem) {
	owners := make(map[int]map[integrations.TMDbKey]bool)
	for _, item := range items {
		if key := sunsetTMDbKey(item); !key.IsZero() {
			if owners[key.ID] == nil {
				owners[key.ID] = make(map[integrations.TMDbKey]bool)
			}
			owners[key.ID][key] = true
		}
	}
	for id, keys := range owners {
		oldName := poster.CacheKey(0, strconv.Itoa(id), "canonical")
		if !s.cache.Has(oldName) {
			continue
		}
		var err error
		if len(keys) > 1 {
			err = s.cache.Delete(oldName)
		} else {
			for key := range keys {
				err = s.cache.Rename(oldName, canonicalPosterKey(key))
			}
		}
		if err != nil {
			slog.Error("Failed to update the name of a cached poster",
				"component", "services", "file", oldName, "error", err)
		}
	}
}

// canonicalPosterKey returns the cache key of the original poster from the *arr app.
// It is the same for all media servers.
func canonicalPosterKey(key integrations.TMDbKey) string {
	return poster.CacheKey(0, key.String(), "canonical")
}

// downloadPoster fetches a poster image from a URL (typically TMDb CDN).
func (s *PosterOverlayService) downloadPoster(posterURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, posterURL, nil) //nolint:gosec // G107: URL is from *arr metadata, not user input
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("HTTP request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d from %s", resp.StatusCode, posterURL)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20)) // 10 MiB max
	if err != nil {
		return nil, fmt.Errorf("read response body: %w", err)
	}
	return data, nil
}
