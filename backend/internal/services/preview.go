package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"

	"capacitarr/internal/db"
	"capacitarr/internal/engine"
	"capacitarr/internal/events"
	"capacitarr/internal/integrations"
)

// IntegrationLister provides read access to enabled integrations and registry construction.
// Defined here to avoid import cycles between PreviewService and IntegrationService.
type IntegrationLister interface {
	ListEnabled() ([]db.IntegrationConfig, error)
	BuildIntegrationRegistry() (*integrations.IntegrationRegistry, error)
	IsShowLevelOnlyEffective(id uint) (bool, error)
}

// RulesProvider provides read access to custom rules.
// Defined here to avoid import cycles between PreviewService and RulesService.
type RulesProvider interface {
	List() ([]db.CustomRule, error)
}

// DiskGroupLister provides read access to disk groups.
// Defined here to avoid import cycles between PreviewService and DiskGroupService.
// Used by PreviewService (List), AnalyticsService, and WatchAnalyticsService (GetByID).
type DiskGroupLister interface {
	List() ([]db.DiskGroup, error)
	GetByID(id uint) (*db.DiskGroup, error)
	DiskChoices() (db.DiskChoices, error)
}

// ApprovalQueueReader provides read access to approval queue items.
// Defined here to avoid import cycles between PreviewService and ApprovalService.
type ApprovalQueueReader interface {
	ListQueue(status string, limit int, diskGroupID *uint) ([]db.ApprovalQueueItem, error)
}

// DeletionStateReader provides read access to the current deletion state.
// Defined here to avoid import cycles between PreviewService and DeletionService.
type DeletionStateReader interface {
	CurrentlyDeleting() string
}

// Preview persist/API guardrails. The in-memory cache may still hold the
// full evaluated set; these limits apply to SQLite persistence and GET /preview.
const (
	defaultPreviewPersistMaxBytes = 8 << 20
	defaultPreviewAPIItemCap      = 2000
)

var (
	previewPersistMaxBytes = defaultPreviewPersistMaxBytes
	previewAPIItemCap      = defaultPreviewAPIItemCap
)

// PreviewResult holds the full result of a score preview computation.
type PreviewResult struct {
	Items       []engine.EvaluatedItem `json:"items"`
	DiskContext *DiskContext           `json:"diskContext"`
	Truncated   bool                   `json:"truncated,omitempty"`
	TotalItems  int                    `json:"totalItems,omitempty"`
}

// DiskContext provides disk usage information for the deletion line in the UI.
type DiskContext struct {
	TotalBytes   int64   `json:"totalBytes"`
	UsedBytes    int64   `json:"usedBytes"`
	TargetPct    float64 `json:"targetPct"`
	ThresholdPct float64 `json:"thresholdPct"`
	BytesToFree  int64   `json:"bytesToFree"`
}

// PreviewService owns the global scored-media preview for the Library
// Management page and other UI consumers. It caches the result of
// evaluating all media items and provides SSE-based notifications when
// the cache is updated or invalidated. The cache is also persisted to the
// database so it survives container restarts.
type PreviewService struct {
	database *gorm.DB
	bus      *events.EventBus

	// Cross-service dependencies (set via SetDependencies)
	integrations IntegrationLister
	preferences  SettingsReader
	rules        RulesProvider
	diskGroups   DiskGroupLister

	// Queue status enrichment dependencies (set via SetQueueDependencies)
	approvalQueue ApprovalQueueReader
	deletionState DeletionStateReader

	// Preview cache
	previewMu    sync.RWMutex
	previewCache *PreviewResult
	previewSF    singleflight.Group

	// Library data of the last run. Unlike the preview, it outlasts a change of the
	// rules, because queued deletions are checked against the new rules with it.
	libraryMu sync.RWMutex
	library   Library

	// Cache invalidation subscriber
	invalidCh chan events.Event
	done      chan struct{}
}

// NewPreviewService creates a new PreviewService.
func NewPreviewService(database *gorm.DB, bus *events.EventBus) *PreviewService {
	return &PreviewService{
		database: database,
		bus:      bus,
		done:     make(chan struct{}),
	}
}

// Wired returns true when all lazily-injected dependencies are non-nil.
// Used by Registry.Validate() to catch missing wiring at startup.
func (s *PreviewService) Wired() bool {
	return s.integrations != nil && s.preferences != nil && s.rules != nil &&
		s.diskGroups != nil && s.approvalQueue != nil && s.deletionState != nil
}

// SetDependencies wires cross-service dependencies that cannot be injected
// at construction time due to circular initialization in the registry.
func (s *PreviewService) SetDependencies(integ IntegrationLister, settings SettingsReader, rules RulesProvider, diskGroups DiskGroupLister) {
	s.integrations = integ
	s.preferences = settings
	s.rules = rules
	s.diskGroups = diskGroups
}

// SetQueueDependencies wires the approval queue and deletion state readers
// used by EnrichWithQueueStatus to annotate preview items with queue state.
func (s *PreviewService) SetQueueDependencies(approval ApprovalQueueReader, deletion DeletionStateReader) {
	s.approvalQueue = approval
	s.deletionState = deletion
}

// GetPreview returns the cached preview result if available, or computes
// a fresh one from scratch (cold start). If force is true, the cache is
// bypassed and a fresh computation is performed. Concurrent cache-miss
// requests are coalesced via singleflight.
func (s *PreviewService) GetPreview(force bool) (*PreviewResult, error) {
	if !force {
		s.previewMu.RLock()
		if s.previewCache != nil {
			result := s.previewCache
			s.previewMu.RUnlock()
			return result, nil
		}
		s.previewMu.RUnlock()
	}

	// Coalesce concurrent cache-miss (or force) requests
	val, err, _ := s.previewSF.Do("preview", func() (any, error) {
		result, buildErr := s.buildPreviewFromScratch()
		if buildErr != nil {
			return nil, buildErr
		}

		s.previewMu.Lock()
		s.previewCache = result
		s.previewMu.Unlock()

		now := time.Now().UTC()
		s.bus.Publish(events.PreviewUpdatedEvent{
			ItemCount: len(result.Items),
			Timestamp: now,
		})
		s.bus.Publish(events.AnalyticsUpdatedEvent{
			ItemCount: len(result.Items),
			Timestamp: now,
		})

		return result, nil
	})
	if err != nil {
		return nil, err
	}

	return val.(*PreviewResult), nil
}

// GetPreviewForAPI returns the preview for GET /preview, capped so a large
// library is not serialized as one unbounded JSON response. The in-memory
// cache is left intact for analytics.
func (s *PreviewService) GetPreviewForAPI(force bool) (*PreviewResult, error) {
	result, err := s.GetPreview(force)
	if err != nil || result == nil {
		return result, err
	}
	return capPreviewForAPI(result), nil
}

func capPreviewForAPI(result *PreviewResult) *PreviewResult {
	total := len(result.Items)
	if total <= previewAPIItemCap {
		out := *result
		out.TotalItems = total
		out.Truncated = false
		return &out
	}
	items := make([]engine.EvaluatedItem, previewAPIItemCap)
	copy(items, result.Items[:previewAPIItemCap])
	return &PreviewResult{
		Items:       items,
		DiskContext: result.DiskContext,
		Truncated:   true,
		TotalItems:  total,
	}
}

// SetPreviewCache populates the cache with pre-fetched, enriched items.
// Called by the poller at the end of each cycle. The service runs
// EvaluateMedia + SortEvaluated + DiskContext assembly internally.
// The result is also persisted to the database for restart recovery.
func (s *PreviewService) SetPreviewCache(items []integrations.MediaItem, prefs db.PreferenceSet, weights map[string]int, rules []db.CustomRule, evalCtx *engine.EvaluationContext) {
	result := s.buildPreview(items, prefs, weights, rules, evalCtx)

	s.previewMu.Lock()
	s.previewCache = result
	s.previewMu.Unlock()

	// Persist to DB for restart recovery
	s.PersistToDB()

	now := time.Now().UTC()
	s.bus.Publish(events.PreviewUpdatedEvent{
		ItemCount: len(result.Items),
		Timestamp: now,
	})
	s.bus.Publish(events.AnalyticsUpdatedEvent{
		ItemCount: len(result.Items),
		Timestamp: now,
	})
}

// Library is the media that queued deletions are checked against.
type Library struct {
	Items   []integrations.MediaItem
	Missing []integrations.MissingData // What the integrations could not provide
	// Incomplete is true if a rule or a collection needed the missing data to protect media.
	Incomplete bool
}

// SetLibrary replaces the library that queued deletions are checked against. An engine
// run calls it before it queues anything.
//
// It keeps the old library if that is complete and the new one is not. Otherwise, media
// would lose its protection while an integration is down. Media that an app could not
// provide also stays, unless it already lacked data. The new library could not tell.
func (s *PreviewService) SetLibrary(library Library) {
	s.libraryMu.Lock()
	defer s.libraryMu.Unlock()
	if library.Incomplete && len(s.library.Items) > 0 && !s.library.Incomplete {
		return
	}
	library.Items = slices.Clone(library.Items)
	loaded := make(map[string]bool, len(library.Items))
	for _, item := range library.Items {
		loaded[db.ItemKey(item.IntegrationID, item.ExternalID)] = true
	}
	hadAllData := !slices.ContainsFunc(s.library.Missing, func(m integrations.MissingData) bool { return m.Kind != integrations.DataMedia })
	for _, old := range s.library.Items {
		notProvided := !loaded[db.ItemKey(old.IntegrationID, old.ExternalID)] &&
			slices.Contains(library.Missing, integrations.MissingData{IntegrationID: old.IntegrationID, Kind: integrations.DataMedia})
		if notProvided && hadAllData {
			library.Items = append(library.Items, old)
		}
	}
	s.library = library
}

// clearLibrary makes the next check load the library again.
func (s *PreviewService) clearLibrary() {
	s.libraryMu.Lock()
	defer s.libraryMu.Unlock()
	s.library = Library{}
}

// Library returns the library data of the last run, and loads it if there is none. The
// caller must not change it.
func (s *PreviewService) Library() (Library, error) {
	if library := s.currentLibrary(); library.Items != nil {
		return library, nil
	}
	// A preview restored from the database lacks the shows of its seasons.
	if _, err := s.GetPreview(true); err != nil {
		return Library{}, err
	}
	return s.currentLibrary(), nil
}

func (s *PreviewService) currentLibrary() Library {
	s.libraryMu.RLock()
	defer s.libraryMu.RUnlock()
	return s.library
}

// GetCachedItems returns the raw MediaItem slice from the preview cache.
// Returns nil if the cache is empty. Implements PreviewDataSource for analytics.
func (s *PreviewService) GetCachedItems() []integrations.MediaItem {
	s.previewMu.RLock()
	defer s.previewMu.RUnlock()
	if s.previewCache == nil {
		return nil
	}
	items := make([]integrations.MediaItem, len(s.previewCache.Items))
	for i, eval := range s.previewCache.Items {
		items[i] = eval.Item
	}
	return items
}

// ItemPath returns the path of a library item, or "" if the library does not
// have it. Loads the library first if the cache is empty. Implements
// ItemPathSource for manual deletes.
func (s *PreviewService) ItemPath(integrationID uint, externalID string) (string, error) {
	result, err := s.GetPreview(false)
	if err != nil {
		return "", err
	}
	for _, eval := range result.Items {
		if eval.Item.IntegrationID == integrationID && eval.Item.ExternalID == externalID {
			return eval.Item.Path, nil
		}
	}
	return "", nil
}

// AddYears fills in the release years of queue entries, so that users can tell items with
// the same title apart. An item that the last run did not find stays without a year.
func (s *PreviewService) AddYears(entries []db.ApprovalQueueItem) {
	items := s.currentLibrary().Items
	if items == nil {
		items = s.GetCachedItems() // After a restart, only the preview is there
	}
	type identity struct {
		integrationID uint
		externalID    string
	}
	years := make(map[identity]int, len(items))
	for i := range items {
		years[identity{items[i].IntegrationID, items[i].ExternalID}] = items[i].Year
	}
	for i := range entries {
		entries[i].Year = years[identity{entries[i].IntegrationID, entries[i].ExternalID}]
	}
}

// GetCachedScoreMap returns a map of "MediaName|MediaType" → score for all
// items in the preview cache. Returns an empty map if the cache is empty.
func (s *PreviewService) GetCachedScoreMap() map[string]float64 {
	s.previewMu.RLock()
	defer s.previewMu.RUnlock()
	if s.previewCache == nil {
		return map[string]float64{}
	}
	scores := make(map[string]float64, len(s.previewCache.Items))
	for _, eval := range s.previewCache.Items {
		key := eval.Item.Title + "|" + string(eval.Item.Type)
		scores[key] = eval.Score
	}
	return scores
}

// InvalidatePreviewCache clears both the in-memory and DB-persisted preview
// cache and publishes an invalidation event so connected clients can show a
// stale indicator. Clearing the persisted cache ensures that stale data
// (e.g. seasons when showLevelOnly was later enabled) cannot be restored
// from the database on next startup.
func (s *PreviewService) InvalidatePreviewCache(reason string) {
	s.previewMu.Lock()
	s.previewCache = nil
	s.previewMu.Unlock()

	// Also clear the DB-persisted cache so stale data is not restored on restart.
	s.ClearPersistedCache()

	s.bus.Publish(events.PreviewInvalidatedEvent{
		Reason: reason,
	})

	slog.Debug("Preview cache invalidated", "component", "preview", "reason", reason)
}

// StartCacheInvalidation subscribes to the event bus and invalidates the
// preview cache when configuration changes that affect scoring are detected.
// Call Stop() to shut down the subscriber goroutine.
func (s *PreviewService) StartCacheInvalidation() {
	s.invalidCh = s.bus.Subscribe()
	go s.runInvalidationListener()
}

// Stop unsubscribes from the event bus and waits for the invalidation
// goroutine to finish.
func (s *PreviewService) Stop() {
	if s.invalidCh != nil {
		s.bus.Unsubscribe(s.invalidCh)
		<-s.done
	}
}

func (s *PreviewService) runInvalidationListener() {
	defer close(s.done)

	for event := range s.invalidCh {
		switch event.(type) {
		case events.SettingsChangedEvent:
			s.InvalidatePreviewCache("settings_changed")
		case events.RuleCreatedEvent:
			s.InvalidatePreviewCache("rule_created")
		case events.RuleUpdatedEvent:
			s.InvalidatePreviewCache("rule_updated")
		case events.RuleDeletedEvent:
			s.InvalidatePreviewCache("rule_deleted")
		case events.IntegrationAddedEvent:
			s.InvalidatePreviewCache("integration_added")
		case events.IntegrationUpdatedEvent:
			s.clearLibrary() // Its IDs may mean other items now
			s.InvalidatePreviewCache("integration_updated")
		case events.IntegrationRemovedEvent:
			s.InvalidatePreviewCache("integration_removed")
		case events.ThresholdChangedEvent:
			s.InvalidatePreviewCache("threshold_changed")
		}
	}
}

// buildPreview evaluates and scores pre-fetched items. Used by
// SetPreviewCache (poller-driven population).
func (s *PreviewService) buildPreview(items []integrations.MediaItem, prefs db.PreferenceSet, weights map[string]int, rules []db.CustomRule, evalCtx *engine.EvaluationContext) *PreviewResult {
	evaluated := engine.EvaluateMedia(items, engine.DefaultFactors(), weights, rules, evalCtx)
	engine.SortEvaluated(evaluated, prefs.TiebreakerMethod)
	s.EnrichWithQueueStatus(evaluated)

	diskCtx := s.buildDiskContext()

	return &PreviewResult{
		Items:       evaluated,
		DiskContext: diskCtx,
	}
}

// buildPreviewFromScratch fetches everything from integrations, enriches,
// evaluates, and scores. Used on cold start (no cache, no poller data).
func (s *PreviewService) buildPreviewFromScratch() (*PreviewResult, error) {
	registry, err := s.integrations.BuildIntegrationRegistry()
	if err != nil {
		return nil, err
	}

	// Pre-fetch enabled integration configs for EvaluationContext construction.
	enabledCfgs, cfgErr := s.integrations.ListEnabled()
	if cfgErr != nil {
		return nil, cfgErr
	}

	// Fetch media items from all MediaSources via the registry
	var allItems []integrations.MediaItem
	var missing []integrations.MissingData
	for id, source := range registry.MediaSources() {
		items, fetchErr := source.GetMediaItems()
		if fetchErr != nil {
			missing = append(missing, integrations.MissingData{IntegrationID: id, Kind: integrations.DataMedia})
			var partial *integrations.PartialMediaError
			if !errors.As(fetchErr, &partial) {
				continue
			}
		}
		for i := range items {
			items[i].SetIntegration(id)
		}

		// When ShowLevelOnly is effectively enabled for this integration,
		// drop season-level items so only show-level entries appear in the
		// preview. Uses the same effective check as the poller so that
		// virtual overrides (e.g., sunset-mode disk groups) are honoured
		// during cold starts too.
		effective, effErr := s.integrations.IsShowLevelOnlyEffective(id)
		if effErr != nil {
			return nil, fmt.Errorf("failed to check show-level-only for integration %d: %w", id, effErr)
		}
		if effective {
			filtered := items[:0]
			for _, item := range items {
				if item.Type != integrations.MediaTypeSeason {
					filtered = append(filtered, item)
				}
			}
			items = filtered
		}

		allItems = append(allItems, items...)
	}

	// Build and run the full enrichment pipeline via the shared function.
	// This is the same pipeline construction used by the poller, ensuring
	// all enrichers (Tautulli, Jellystat, Tracearr, etc.) are registered
	// consistently across both paths.
	pipeline := integrations.BuildFullPipeline(registry)
	enrichStats := pipeline.Run(allItems)

	prefs, err := s.preferences.GetPreferences()
	if err != nil {
		return nil, err
	}

	weights, err := s.preferences.GetWeightMap()
	if err != nil {
		return nil, err
	}

	rules, err := s.rules.List()
	if err != nil {
		return nil, err
	}

	// Build EvaluationContext from enabled integrations so the scoring engine
	// can exclude factors whose prerequisites are not met.
	// Layer 1: Derive broken types from LastError on enabled integration configs.
	// Layer 2: Capture failed enrichment capabilities from the pipeline run.
	configTypes := make([]string, 0, len(enabledCfgs))
	var brokenTypes []string
	for _, cfg := range enabledCfgs {
		configTypes = append(configTypes, cfg.Type)
		if cfg.LastError != "" {
			brokenTypes = append(brokenTypes, cfg.Type)
		}
	}
	evalCtx := engine.NewEvaluationContext(configTypes, brokenTypes)
	if len(enrichStats.FailedCapabilities) > 0 {
		failedCaps := make(map[string]bool, len(enrichStats.FailedCapabilities))
		for _, cap := range enrichStats.FailedCapabilities {
			failedCaps[cap] = true
		}
		evalCtx.FailedEnrichmentCapabilities = failedCaps
	}

	missing = append(missing, enrichStats.Missing...)
	s.SetLibrary(Library{Items: allItems, Missing: missing, Incomplete: len(NeededData(missing, rules, enabledCfgs)) > 0})

	return s.buildPreview(allItems, prefs, weights, rules, evalCtx), nil
}

// EnrichWithQueueStatus annotates each EvaluatedItem with its current queue
// state (pending, approved, user_initiated, deleting). This is a best-effort
// enrichment — if the approval queue or deletion state is unavailable, items
// are left unannotated.
func (s *PreviewService) EnrichWithQueueStatus(items []engine.EvaluatedItem) {
	if s.approvalQueue == nil && s.deletionState == nil {
		return
	}

	// Build lookup map from approval queue: "mediaName|mediaType" → queueInfo
	type queueInfo struct {
		status        string
		userInitiated bool
		id            uint
	}
	lookup := make(map[string]queueInfo)

	if s.approvalQueue != nil {
		// Fetch pending items
		pending, err := s.approvalQueue.ListQueue(db.StatusPending, 10000, nil)
		if err != nil {
			slog.Error("Failed to fetch pending approval queue for enrichment", "component", "preview", "error", err)
		} else {
			for _, entry := range pending {
				key := db.MediaKey(entry.MediaName, entry.MediaType)
				lookup[key] = queueInfo{status: db.StatusPending, userInitiated: entry.UserInitiated, id: entry.ID}
			}
		}

		// Fetch approved items
		approved, err := s.approvalQueue.ListQueue(db.StatusApproved, 10000, nil)
		if err != nil {
			slog.Error("Failed to fetch approved approval queue for enrichment", "component", "preview", "error", err)
		} else {
			for _, entry := range approved {
				key := db.MediaKey(entry.MediaName, entry.MediaType)
				lookup[key] = queueInfo{status: db.StatusApproved, userInitiated: entry.UserInitiated, id: entry.ID}
			}
		}
	}

	// Check currently deleting item
	var currentlyDeleting string
	if s.deletionState != nil {
		currentlyDeleting = s.deletionState.CurrentlyDeleting()
	}

	// Annotate items
	for i := range items {
		title := items[i].Item.Title
		mediaType := string(items[i].Item.Type)
		key := db.MediaKey(title, mediaType)

		// Check if currently being deleted (highest priority)
		if currentlyDeleting != "" && currentlyDeleting == title {
			items[i].QueueStatus = "deleting"
			if info, ok := lookup[key]; ok {
				items[i].ApprovalQueueID = &info.id
			}
			continue
		}

		// Check approval queue
		if info, ok := lookup[key]; ok {
			id := info.id
			items[i].ApprovalQueueID = &id
			if info.userInitiated {
				items[i].QueueStatus = "user_initiated"
			} else {
				items[i].QueueStatus = info.status
			}
		}
	}
}

// buildDiskContext assembles the DiskContext from disk groups.
func (s *PreviewService) buildDiskContext() *DiskContext {
	diskGroups, err := s.diskGroups.List()
	if err != nil {
		// Best effort: the scores are still useful without the disk context.
		slog.Error("Failed to load disk groups for the preview", "component", "preview", "error", err)
		return nil
	}

	if len(diskGroups) == 0 {
		return nil
	}

	var bestGroup *db.DiskGroup
	var bestBytesToFree int64

	for i := range diskGroups {
		dg := &diskGroups[i]
		if dg.TotalBytes == 0 {
			continue
		}
		usedPct := float64(dg.UsedBytes) / float64(dg.TotalBytes) * 100
		var btf int64
		if usedPct >= dg.ThresholdPct {
			btf = dg.UsedBytes - int64(float64(dg.TotalBytes)*dg.TargetPct/100)
			if btf < 0 {
				btf = 0
			}
		}
		if bestGroup == nil || btf > bestBytesToFree {
			bestGroup = dg
			bestBytesToFree = btf
		}
	}

	if bestGroup == nil {
		return nil
	}

	return &DiskContext{
		TotalBytes:   bestGroup.TotalBytes,
		UsedBytes:    bestGroup.UsedBytes,
		TargetPct:    bestGroup.TargetPct,
		ThresholdPct: bestGroup.ThresholdPct,
		BytesToFree:  bestBytesToFree,
	}
}

// ─── DB persistence (restart recovery) ──────────────────────────────────────

// LoadFromDB loads the persisted preview cache from the database.
// Called once during startup to restore the last engine run's data so the
// dashboard and analytics have data immediately without waiting for the
// first engine run. Returns true if data was loaded, false otherwise.
func (s *PreviewService) LoadFromDB() bool {
	var row db.MediaCache
	if err := s.database.First(&row, 1).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			slog.Error("Failed to load persisted media cache", "component", "preview", "error", err)
			return false
		}
		slog.Debug("No persisted media cache found — dashboard will populate on first engine run",
			"component", "preview")
		return false
	}

	var result PreviewResult
	if err := json.Unmarshal([]byte(row.PreviewJSON), &result); err != nil {
		slog.Error("Failed to deserialize persisted media cache",
			"component", "preview", "error", err)
		return false
	}

	s.previewMu.Lock()
	s.previewCache = &result
	s.previewMu.Unlock()

	slog.Info("Restored media cache from database",
		"component", "preview", "items", row.ItemCount,
		"cachedAt", row.UpdatedAt.Format(time.RFC3339))
	return true
}

// PersistToDB writes the current preview cache to the database for restart
// recovery. Called at the end of each engine cycle after SetPreviewCache.
// Uses an upsert pattern (delete + create) to replace the singleton row.
func (s *PreviewService) PersistToDB() {
	s.previewMu.RLock()
	cache := s.previewCache
	s.previewMu.RUnlock()

	if cache == nil {
		return
	}

	data, err := json.Marshal(cache)
	if err != nil {
		slog.Error("Failed to serialize preview cache for persistence",
			"component", "preview", "error", err)
		return
	}

	if len(data) > previewPersistMaxBytes {
		slog.Warn("Skipping preview persist — JSON exceeds size guard; keeping previous row",
			"component", "preview", "bytes", len(data), "limit", previewPersistMaxBytes,
			"items", len(cache.Items))
		return
	}

	row := db.MediaCache{
		ID:          1,
		PreviewJSON: string(data),
		ItemCount:   len(cache.Items),
		UpdatedAt:   time.Now().UTC(),
	}

	// Upsert: delete existing then create inside a transaction so a crash
	// between the two operations cannot leave the persisted cache empty.
	// SQLite doesn't support ON CONFLICT with CHECK constraints reliably,
	// so explicit delete+create within a single tx is the safest approach.
	if err := s.database.Transaction(func(tx *gorm.DB) error {
		if delErr := tx.Where("id = ?", 1).Delete(&db.MediaCache{}).Error; delErr != nil {
			return fmt.Errorf("failed to clear old media cache row: %w", delErr)
		}
		if createErr := tx.Create(&row).Error; createErr != nil {
			return fmt.Errorf("failed to persist media cache: %w", createErr)
		}
		return nil
	}); err != nil {
		slog.Error("Failed to persist media cache to database",
			"component", "preview", "error", err)
		return
	}

	slog.Debug("Persisted media cache to database",
		"component", "preview", "items", row.ItemCount)
}

// ClearPersistedCache deletes the media cache row from the database.
// Called by DataService.Reset to clear all scraped data.
func (s *PreviewService) ClearPersistedCache() {
	if err := s.database.Where("id = ?", 1).Delete(&db.MediaCache{}).Error; err != nil {
		slog.Error("Failed to clear persisted media cache",
			"component", "preview", "error", err)
	}
}
