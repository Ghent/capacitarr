package integrations

import (
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// logEnrichmentResult logs enrichment match statistics at Info level with match
// rate, and issues a Warn if the enricher processed items but produced zero
// matches (likely a configuration error or expired credential).
func logEnrichmentResult(enricherName string, itemCount, libraryItems, matched int, extraAttrs ...any) {
	unmatched := itemCount - matched
	var matchRate string
	if itemCount > 0 {
		matchRate = fmt.Sprintf("%.1f%%", float64(matched)/float64(itemCount)*100)
	} else {
		matchRate = "N/A"
	}

	attrs := make([]any, 0, 14+len(extraAttrs))
	attrs = append(attrs,
		"component", "enrichment",
		"enricher", enricherName,
		"itemCount", itemCount,
		"libraryItems", libraryItems,
		"matched", matched,
		"unmatched", unmatched,
		"matchRate", matchRate,
	)
	attrs = append(attrs, extraAttrs...)

	if matched == 0 && libraryItems > 0 {
		slog.Warn("Enrichment produced zero matches — check integration configuration", attrs...)
	} else {
		slog.Info("Enrichment complete", attrs...)
	}
}

// ─── BulkWatchEnricher ──────────────────────────────────────────────────────

// BulkWatchEnricher enriches media items with bulk watch data from any
// WatchDataProvider (Plex, Jellyfin, Emby). Only populates items that don't
// already have watch data (PlayCount == 0) so higher-priority enrichers win.
// Matches items by TMDb ID for deterministic, unambiguous matching.
type BulkWatchEnricher struct {
	name     string
	priority int
	provider WatchDataProvider
}

// NewBulkWatchEnricher creates an enricher wrapping a WatchDataProvider.
func NewBulkWatchEnricher(name string, priority int, provider WatchDataProvider) *BulkWatchEnricher {
	return &BulkWatchEnricher{name: name, priority: priority, provider: provider}
}

// Name implements Enricher.
func (e *BulkWatchEnricher) Name() string { return e.name }

// Priority implements Enricher.
func (e *BulkWatchEnricher) Priority() int { return e.priority }

// EnrichmentCapability implements EnrichmentCapabilityProvider.
func (e *BulkWatchEnricher) EnrichmentCapability() string { return EnrichCapWatchData }

// Enrich implements Enricher by fetching bulk watch data and merging by TMDb ID.
func (e *BulkWatchEnricher) Enrich(items []MediaItem) error {
	watchMap, err := e.provider.GetBulkWatchData()
	if err != nil {
		return fmt.Errorf("bulk watch enricher: %w", err)
	}
	matched := 0
	for i := range items {
		item := &items[i]
		if item.TMDbID == 0 {
			continue // Skip items without TMDb ID
		}
		if wd, ok := watchMap[item.TMDbID]; ok {
			// Only enrich if no higher-priority enricher already set watch data
			if item.PlayCount == 0 {
				item.PlayCount = wd.PlayCount
				item.LastPlayed = wd.LastPlayed
				if len(wd.Users) > 0 {
					item.WatchedByUsers = wd.Users
				}
				matched++
			}
			// Bridge media server library date to item's AddedAt.
			// The media server date is the most accurate "file on disk" signal
			// because it comes from the library scanner detecting the file.
			// Override the *arr date if the media server date is more recent
			// (i.e., closer to when the file actually appeared).
			if wd.AddedAt != nil {
				if item.AddedAt == nil || wd.AddedAt.After(*item.AddedAt) {
					item.AddedAt = wd.AddedAt
				}
			}
		}
	}
	logEnrichmentResult(e.name, len(items), len(watchMap), matched)
	return nil
}

// Verify BulkWatchEnricher satisfies Enricher at compile time.
var _ Enricher = (*BulkWatchEnricher)(nil)

// ─── TautulliEnricher ───────────────────────────────────────────────────────

// TautulliEnricher enriches items one-by-one using Tautulli's per-rating-key
// history API. Higher priority than bulk providers since Tautulli provides
// richer data (play counts, per-user history, watch durations).
//
// Tautulli queries by Plex ratingKey, but *arr items have TMDb IDs as their
// primary identifier. The tmdbToRatingKey map bridges this gap — it maps
// TMDb IDs to Plex ratingKeys, built from PlexClient during the same poll cycle.
type TautulliEnricher struct {
	client          *TautulliClient
	tmdbToRatingKey map[int]string // TMDb ID → Plex ratingKey
}

// NewTautulliEnricher creates an enricher wrapping a TautulliClient with a
// TMDb→RatingKey lookup map for translating *arr item IDs to Plex rating keys.
func NewTautulliEnricher(client *TautulliClient, tmdbToRatingKey map[int]string) *TautulliEnricher {
	return &TautulliEnricher{client: client, tmdbToRatingKey: tmdbToRatingKey}
}

// Name implements Enricher.
func (e *TautulliEnricher) Name() string { return "Tautulli Watch History" }

// Priority implements Enricher. Priority 10 is highest for watch data.
func (e *TautulliEnricher) Priority() int { return 10 }

// EnrichmentCapability implements EnrichmentCapabilityProvider.
func (e *TautulliEnricher) EnrichmentCapability() string { return EnrichCapWatchData }

// Enrich implements Enricher by fetching all Tautulli history in bulk and
// aggregating by rating key. This replaces the previous per-item query pattern
// (N HTTP calls) with a single paginated bulk fetch (1-20 HTTP calls).
//
// Uses the TMDb→RatingKey map to translate *arr TMDb IDs into Plex rating keys,
// and a reverse map (ratingKey→TMDb ID) to match aggregated history back to items.
func (e *TautulliEnricher) Enrich(items []MediaItem) error {
	if len(e.tmdbToRatingKey) == 0 {
		slog.Debug("Tautulli enricher skipped — no TMDb→RatingKey mappings available",
			"component", "enrichment")
		return nil
	}

	// Fetch all history in bulk (paginated at 1000 entries per call)
	allHistory, err := e.client.getAllHistory()
	if err != nil {
		return fmt.Errorf("tautulli bulk history: %w", err)
	}

	// Build reverse map: ratingKey → TMDb ID for matching
	ratingKeyToTMDb := make(map[string]int, len(e.tmdbToRatingKey))
	for tmdbID, rk := range e.tmdbToRatingKey {
		ratingKeyToTMDb[rk] = tmdbID
	}

	// Aggregate history entries by effective rating key.
	// Movies: use rating_key directly.
	// Episodes: use grandparent_rating_key (the show's key) to aggregate
	//           all episode watches under the parent show.
	type historyAgg struct {
		playCount  int
		lastPlayed int64 // Unix epoch of most recent play
		users      map[string]bool
	}
	aggByKey := make(map[string]*historyAgg)

	for _, entry := range allHistory {
		var key string
		switch entry.MediaType {
		case string(MediaTypeEpisode):
			key = string(entry.GrandparentRatingKey)
		default:
			key = string(entry.RatingKey)
		}
		if key == "" {
			continue
		}

		agg, ok := aggByKey[key]
		if !ok {
			agg = &historyAgg{users: make(map[string]bool)}
			aggByKey[key] = agg
		}
		agg.playCount++
		if entry.User != "" {
			agg.users[entry.User] = true
		}
		if int64(entry.Date) > agg.lastPlayed {
			agg.lastPlayed = int64(entry.Date)
		}
	}

	// Match aggregated history to items via TMDb ID
	matched := 0
	for i := range items {
		item := &items[i]
		if item.TMDbID == 0 {
			continue
		}
		ratingKey, ok := e.tmdbToRatingKey[item.TMDbID]
		if !ok {
			continue
		}
		agg, ok := aggByKey[ratingKey]
		if !ok || agg.playCount == 0 {
			continue
		}

		item.PlayCount = agg.playCount
		if agg.lastPlayed > 0 {
			t := time.Unix(agg.lastPlayed, 0)
			item.LastPlayed = &t
		}
		users := make([]string, 0, len(agg.users))
		for u := range agg.users {
			users = append(users, u)
		}
		if len(users) > 0 {
			item.WatchedByUsers = users
		}
		matched++
	}
	logEnrichmentResult("Tautulli Watch History", len(items), len(aggByKey), matched,
		"ratingKeyMappings", len(e.tmdbToRatingKey), "historyEntries", len(allHistory))
	return nil
}

// Verify TautulliEnricher satisfies Enricher at compile time.
var _ Enricher = (*TautulliEnricher)(nil)

// ─── JellystatEnricher ──────────────────────────────────────────────────────

// JellystatEnricher enriches items with watch data from Jellystat (Jellyfin
// analytics). Like TautulliEnricher, it runs at priority 10 (highest for watch
// data) and provides richer per-user stats than Jellyfin's native bulk API.
//
// Jellystat stores items by Jellyfin Item ID, so resolution to TMDb IDs
// requires the jellyfinIDToTMDbID map — built from JellyfinClient's
// ProviderIDs during the same poll cycle.
type JellystatEnricher struct {
	client             *JellystatClient
	jellyfinIDToTMDbID map[string]int // Jellyfin Item ID → TMDb ID
}

// NewJellystatEnricher creates an enricher wrapping a JellystatClient with
// a Jellyfin Item ID → TMDb ID lookup map for resolving Jellystat items.
func NewJellystatEnricher(client *JellystatClient, jellyfinIDToTMDbID map[string]int) *JellystatEnricher {
	return &JellystatEnricher{client: client, jellyfinIDToTMDbID: jellyfinIDToTMDbID}
}

// Name implements Enricher.
func (e *JellystatEnricher) Name() string { return "Jellystat Watch History" }

// Priority implements Enricher. Priority 10 is highest for watch data.
func (e *JellystatEnricher) Priority() int { return 10 }

// EnrichmentCapability implements EnrichmentCapabilityProvider.
func (e *JellystatEnricher) EnrichmentCapability() string { return EnrichCapWatchData }

// Enrich implements Enricher by fetching bulk watch stats from Jellystat and
// matching items by TMDb ID.
func (e *JellystatEnricher) Enrich(items []MediaItem) error {
	if len(e.jellyfinIDToTMDbID) == 0 {
		slog.Debug("Jellystat enricher skipped — no Jellyfin ID→TMDb ID mappings available",
			"component", "enrichment")
		return nil
	}

	watchMap, err := e.client.GetBulkWatchStats(e.jellyfinIDToTMDbID)
	if err != nil {
		return fmt.Errorf("jellystat enricher: %w", err)
	}

	matched := 0
	for i := range items {
		item := &items[i]
		if item.TMDbID == 0 {
			continue
		}
		if wd, ok := watchMap[item.TMDbID]; ok {
			item.PlayCount = wd.PlayCount
			item.LastPlayed = wd.LastPlayed
			if len(wd.Users) > 0 {
				item.WatchedByUsers = wd.Users
			}
			matched++
		}
	}
	logEnrichmentResult("Jellystat Watch History", len(items), len(watchMap), matched,
		"jellyfinMappings", len(e.jellyfinIDToTMDbID))
	return nil
}

// Verify JellystatEnricher satisfies Enricher at compile time.
var _ Enricher = (*JellystatEnricher)(nil)

// ─── RequestEnricher ────────────────────────────────────────────────────────

// requestAgg accumulates request data for a single TMDb ID across
// multiple Seerr requests (e.g. when several users request the same item).
type requestAgg struct {
	requestedBy string
	count       int
}

// RequestEnricher enriches items with media request data from a RequestProvider
// (Seerr/Overseerr/Jellyseerr). Matches by TMDb ID and aggregates request
// counts when multiple users request the same item.
type RequestEnricher struct {
	provider RequestProvider
}

// NewRequestEnricher creates an enricher wrapping a RequestProvider.
func NewRequestEnricher(provider RequestProvider) *RequestEnricher {
	return &RequestEnricher{provider: provider}
}

// Name implements Enricher.
func (e *RequestEnricher) Name() string { return "Seerr Request Data" }

// Priority implements Enricher.
func (e *RequestEnricher) Priority() int { return 30 }

// EnrichmentCapability implements EnrichmentCapabilityProvider.
func (e *RequestEnricher) EnrichmentCapability() string { return EnrichCapRequestData }

// Enrich implements Enricher by matching items to media requests via TMDb ID.
// Aggregates multiple requests per TMDb ID so RequestCount reflects the true
// number of Seerr requests and RequestedBy stores the first requestor.
func (e *RequestEnricher) Enrich(items []MediaItem) error {
	requests, err := e.provider.GetRequestedMedia()
	if err != nil {
		return fmt.Errorf("request enricher: %w", err)
	}
	// Build aggregated lookup by TMDb ID — count requests and keep first requestor
	requestMap := make(map[int]requestAgg)
	for _, req := range requests {
		agg := requestMap[req.TMDbID]
		agg.count++
		if agg.requestedBy == "" {
			agg.requestedBy = req.RequestedBy
		}
		requestMap[req.TMDbID] = agg
	}
	matched := 0
	for i := range items {
		item := &items[i]
		if item.TMDbID > 0 {
			if agg, ok := requestMap[item.TMDbID]; ok {
				item.IsRequested = true
				item.RequestedBy = agg.requestedBy
				item.RequestCount = agg.count
				matched++
			}
		}
	}
	logEnrichmentResult("Seerr Request Data", len(items), len(requests), matched)
	return nil
}

// Verify RequestEnricher satisfies Enricher at compile time.
var _ Enricher = (*RequestEnricher)(nil)

// ─── WatchlistEnricher ──────────────────────────────────────────────────────

// WatchlistEnricher enriches items with watchlist/favorites data from
// WatchlistProvider implementations (Plex on-deck, Jellyfin/Emby favorites).
// Multiple providers can be combined — only the first hit per item wins.
type WatchlistEnricher struct {
	name     string
	priority int
	provider WatchlistProvider
}

// NewWatchlistEnricher creates an enricher wrapping a WatchlistProvider.
func NewWatchlistEnricher(name string, priority int, provider WatchlistProvider) *WatchlistEnricher {
	return &WatchlistEnricher{name: name, priority: priority, provider: provider}
}

// Name implements Enricher.
func (e *WatchlistEnricher) Name() string { return e.name }

// Priority implements Enricher.
func (e *WatchlistEnricher) Priority() int { return e.priority }

// EnrichmentCapability implements EnrichmentCapabilityProvider.
func (e *WatchlistEnricher) EnrichmentCapability() string { return EnrichCapWatchlist }

// Enrich implements Enricher by applying watchlist flags to items via TMDb ID matching.
func (e *WatchlistEnricher) Enrich(items []MediaItem) error {
	watchlistSet, err := e.provider.GetWatchlistItems()
	if err != nil {
		return fmt.Errorf("watchlist enricher: %w", err)
	}
	if len(watchlistSet) == 0 {
		return nil
	}
	matched := 0
	for i := range items {
		item := &items[i]
		if item.OnWatchlist {
			continue // Already set by a higher-priority enricher
		}
		if item.TMDbID == 0 {
			continue // Skip items without TMDb ID
		}
		if watchlistSet[item.TMDbID] {
			item.OnWatchlist = true
			matched++
		}
	}
	logEnrichmentResult(e.name, len(items), len(watchlistSet), matched)
	return nil
}

// Verify WatchlistEnricher satisfies Enricher at compile time.
var _ Enricher = (*WatchlistEnricher)(nil)

// ─── CollectionEnricher ─────────────────────────────────────────────────────

// CollectionEnricher enriches *arr items with collection membership data from
// any CollectionDataProvider (Plex, Jellyfin, Emby). Matches items by TMDb ID
// to bridge media server collection/box set data onto *arr items.
// Only populates items that don't already have collections so native collection
// data from *arr sources (e.g., Radarr's TMDb collections) takes precedence.
type CollectionEnricher struct {
	name          string
	priority      int
	integrationID uint // Source integration that provides this collection data
	provider      CollectionDataProvider
}

// NewCollectionEnricher creates an enricher wrapping a CollectionDataProvider.
// integrationID identifies which integration provides this collection data,
// used by CollectionSources tracking for per-source collection deletion toggles.
func NewCollectionEnricher(name string, priority int, integrationID uint, provider CollectionDataProvider) *CollectionEnricher {
	return &CollectionEnricher{name: name, priority: priority, integrationID: integrationID, provider: provider}
}

// Name implements Enricher.
func (e *CollectionEnricher) Name() string { return e.name }

// Priority implements Enricher.
func (e *CollectionEnricher) Priority() int { return e.priority }

// Enrich implements Enricher by fetching collection memberships and merging by TMDb ID.
// Merges collections from this source with any existing collections (e.g., Radarr's native
// TMDb data), deduplicating by name. Tracks CollectionSources for per-source toggle checks.
func (e *CollectionEnricher) Enrich(items []MediaItem) error {
	collectionMap, err := e.provider.GetCollectionMemberships()
	if err != nil {
		return fmt.Errorf("collection enricher: %w", err)
	}
	if len(collectionMap) == 0 {
		return nil
	}
	matched := 0
	for i := range items {
		item := &items[i]
		if item.TMDbID == 0 {
			continue
		}
		collections, ok := collectionMap[item.TMDbID]
		if !ok || len(collections) == 0 {
			continue
		}

		// Initialize CollectionSources if needed
		if item.CollectionSources == nil {
			item.CollectionSources = make(map[string]uint)
		}

		// Build a set of existing collection names for dedup
		existing := make(map[string]bool, len(item.Collections))
		for _, c := range item.Collections {
			existing[c] = true
		}

		// Merge new collections, deduplicating names
		for _, col := range collections {
			if !existing[col] {
				item.Collections = append(item.Collections, col)
				existing[col] = true
			}
			// Always set source attribution for this provider's collections,
			// even if the name already existed (last writer wins for source).
			// This means the media server source takes precedence for shared names.
			item.CollectionSources[col] = e.integrationID
		}
		matched++
	}
	logEnrichmentResult(e.name, len(items), len(collectionMap), matched)
	return nil
}

// Verify CollectionEnricher satisfies Enricher at compile time.
var _ Enricher = (*CollectionEnricher)(nil)

// ─── LabelEnricher ──────────────────────────────────────────────────────────

// LabelEnricher enriches *arr items with label/tag data from any
// LabelDataProvider (Plex Labels, Jellyfin Tags, Emby Tags). Matches items
// by TMDb ID. Multiple LabelEnrichers can run (one per media server), and
// labels are merged with deduplication.
type LabelEnricher struct {
	name          string
	priority      int
	integrationID uint
	provider      LabelDataProvider
}

// NewLabelEnricher creates an enricher wrapping a LabelDataProvider.
// integrationID identifies which integration provides this label data.
func NewLabelEnricher(name string, priority int, integrationID uint, provider LabelDataProvider) *LabelEnricher {
	return &LabelEnricher{name: name, priority: priority, integrationID: integrationID, provider: provider}
}

// Name implements Enricher.
func (e *LabelEnricher) Name() string { return e.name }

// Priority implements Enricher.
func (e *LabelEnricher) Priority() int { return e.priority }

// Enrich implements Enricher by fetching label memberships and merging by TMDb ID.
// Merges labels from this source with any existing labels, deduplicating by name.
func (e *LabelEnricher) Enrich(items []MediaItem) error {
	labelMap, err := e.provider.GetLabelMemberships()
	if err != nil {
		return fmt.Errorf("label enricher: %w", err)
	}
	if len(labelMap) == 0 {
		return nil
	}
	matched := 0
	for i := range items {
		item := &items[i]
		if item.TMDbID == 0 {
			continue
		}
		labels, ok := labelMap[item.TMDbID]
		if !ok || len(labels) == 0 {
			continue
		}

		// Build dedup set from existing labels
		existing := make(map[string]bool, len(item.Labels))
		for _, l := range item.Labels {
			existing[l] = true
		}

		for _, lbl := range labels {
			if !existing[lbl] {
				item.Labels = append(item.Labels, lbl)
				existing[lbl] = true
			}
		}
		matched++
	}
	logEnrichmentResult(e.name, len(items), len(labelMap), matched)
	return nil
}

// Verify LabelEnricher satisfies Enricher at compile time.
var _ Enricher = (*LabelEnricher)(nil)

// ─── CrossReferenceEnricher ─────────────────────────────────────────────────

// CrossReferenceEnricher runs after all other enrichers to reconcile
// cross-references: did the user who requested an item also watch it?
type CrossReferenceEnricher struct{}

// NewCrossReferenceEnricher creates the cross-reference enricher.
func NewCrossReferenceEnricher() *CrossReferenceEnricher {
	return &CrossReferenceEnricher{}
}

// Name implements Enricher.
func (e *CrossReferenceEnricher) Name() string { return "Cross-Reference" }

// Priority implements Enricher. Always runs last at priority 100.
func (e *CrossReferenceEnricher) Priority() int { return 100 }

// Enrich implements Enricher by reconciling requestor vs watched-by.
func (e *CrossReferenceEnricher) Enrich(items []MediaItem) error {
	for i := range items {
		item := &items[i]
		if item.IsRequested && item.RequestedBy != "" && len(item.WatchedByUsers) > 0 {
			for _, user := range item.WatchedByUsers {
				if strings.EqualFold(user, item.RequestedBy) {
					item.WatchedByRequestor = true
					break
				}
			}
		}
	}
	return nil
}

// SkipZeroMatchTracking implements ZeroMatchExempt. The cross-reference
// enricher reconciles data from other enrichers (requestor vs watched-by)
// rather than contributing new field values, so it always produces zero
// new matches and should not be flagged in zero-match diagnostics.
func (e *CrossReferenceEnricher) SkipZeroMatchTracking() bool { return true }

// Verify CrossReferenceEnricher satisfies Enricher and ZeroMatchExempt at compile time.
var _ Enricher = (*CrossReferenceEnricher)(nil)
var _ ZeroMatchExempt = (*CrossReferenceEnricher)(nil)

// ─── Pipeline builder ───────────────────────────────────────────────────────

// BuildEnrichmentPipeline constructs an EnrichmentPipeline from an
// IntegrationRegistry, automatically discovering which enrichers to add
// based on registered capabilities.
func BuildEnrichmentPipeline(registry *IntegrationRegistry) *EnrichmentPipeline {
	pipeline := NewEnrichmentPipeline()

	// Tautulli enrichers (priority 10 — highest for watch data)
	// Tautulli doesn't implement WatchDataProvider, so we check for the
	// concrete type via the Connectable+type assertion pattern. Actually,
	// Tautulli is registered via factory; we need to detect it.
	// Since the registry stores clients by interface, we iterate connectors
	// and check for *TautulliClient.
	for _, client := range registry.WatchProviders() {
		// WatchDataProviders get bulk enrichers at priority 20 (after Tautulli)
		pipeline.Add(NewBulkWatchEnricher("Bulk Watch Data", 20, client))
	}

	// Request enrichers (priority 30)
	for _, provider := range registry.RequestProviders() {
		pipeline.Add(NewRequestEnricher(provider))
	}

	// Watchlist enrichers (priority 40)
	for _, provider := range registry.WatchlistProviders() {
		pipeline.Add(NewWatchlistEnricher("Watchlist/Favorites", 40, provider))
	}

	// Collection enrichers (priority 50 — after watch data, before cross-reference)
	for id, provider := range registry.CollectionDataProviders() {
		pipeline.Add(NewCollectionEnricher("Collection Data", 50, id, provider))
	}

	// Label enrichers (priority 55 — after collections, before cross-reference)
	for id, provider := range registry.LabelDataProviders() {
		pipeline.Add(NewLabelEnricher("Label Data", 55, id, provider))
	}

	// Cross-reference enricher always added last (priority 100)
	pipeline.Add(NewCrossReferenceEnricher())

	return pipeline
}

// RegisterTautulliEnrichers scans connectors for TautulliClient instances and
// adds TautulliEnricher to the pipeline. Called separately because Tautulli
// doesn't implement WatchDataProvider (it uses per-item queries, not bulk).
// The tmdbToRatingKey map translates TMDb IDs (from *arr items) to Plex rating
// keys (which Tautulli uses for history queries). This map is built from
// PlexClient during the same poll cycle.
func RegisterTautulliEnrichers(pipeline *EnrichmentPipeline, registry *IntegrationRegistry, tmdbToRatingKey map[int]string) {
	for id := range registry.Connectors() {
		if tautulli, ok := registry.TautulliClient(id); ok {
			pipeline.Add(NewTautulliEnricher(tautulli, tmdbToRatingKey))
			slog.Debug("Added TautulliEnricher to pipeline", "component", "enrichment",
				"integrationID", id, "tmdbMappings", len(tmdbToRatingKey))
		}
	}
}

// RegisterJellystatEnrichers scans connectors for JellystatClient instances and
// adds JellystatEnricher to the pipeline. Called separately because Jellystat
// doesn't implement WatchDataProvider (it requires a Jellyfin ID→TMDb ID map
// that must be injected externally). The jellyfinIDToTMDbID map translates
// Jellyfin Item IDs to TMDb IDs, built from JellyfinClient during the same
// poll cycle.
func RegisterJellystatEnrichers(pipeline *EnrichmentPipeline, registry *IntegrationRegistry, jellyfinIDToTMDbID map[string]int) {
	for id := range registry.Connectors() {
		if jellystat, ok := registry.JellystatClient(id); ok {
			pipeline.Add(NewJellystatEnricher(jellystat, jellyfinIDToTMDbID))
			slog.Debug("Added JellystatEnricher to pipeline", "component", "enrichment",
				"integrationID", id, "jellyfinMappings", len(jellyfinIDToTMDbID))
		}
	}
}

// ─── TracearrEnricher ───────────────────────────────────────────────────────

// TracearrEnricher enriches items with watch data from Tracearr (multi-server
// analytics). Like TautulliEnricher and JellystatEnricher, it runs at priority
// 10 (highest for watch data) and provides engagement-based play counts.
//
// Tracearr's Public API exposes session history (individual play sessions).
// The enricher fetches all history and aggregates play counts per title,
// matching *arr items by normalized title + year comparison.
type TracearrEnricher struct {
	client *TracearrClient
}

// NewTracearrEnricher creates an enricher wrapping a TracearrClient.
func NewTracearrEnricher(client *TracearrClient) *TracearrEnricher {
	return &TracearrEnricher{client: client}
}

// Name implements Enricher.
func (e *TracearrEnricher) Name() string { return "Tracearr Watch History" }

// Priority implements Enricher. Priority 10 is highest for watch data.
func (e *TracearrEnricher) Priority() int { return 10 }

// EnrichmentCapability implements EnrichmentCapabilityProvider.
func (e *TracearrEnricher) EnrichmentCapability() string { return EnrichCapWatchData }

// Enrich implements Enricher by fetching session history from Tracearr's Public
// API and aggregating play counts per title. Matches *arr items by normalized
// title + year comparison (movies) or normalized title comparison (shows).
func (e *TracearrEnricher) Enrich(items []MediaItem) error {
	history, err := e.client.GetWatchHistory()
	if err != nil {
		return fmt.Errorf("tracearr enricher: %w", err)
	}

	// Aggregate sessions into per-title play counts, user lists, and most
	// recent session date. Key: normalized "title|year" for movies,
	// "showtitle" for episodes.
	type watchAgg struct {
		playCount  int
		users      map[string]bool
		lastPlayed time.Time // most recent session timestamp
	}
	titleMap := make(map[string]*watchAgg)

	for _, session := range history {
		var key string
		switch {
		case session.MediaType == string(MediaTypeEpisode) && session.ShowTitle != "":
			key = strings.ToLower(strings.TrimSpace(session.ShowTitle))
		case session.MediaTitle != "":
			key = fmt.Sprintf("%s|%d", strings.ToLower(strings.TrimSpace(session.MediaTitle)), session.Year)
		default:
			continue
		}

		agg, ok := titleMap[key]
		if !ok {
			agg = &watchAgg{users: make(map[string]bool)}
			titleMap[key] = agg
		}
		agg.playCount++
		if session.User.Username != "" {
			agg.users[session.User.Username] = true
		}
		// Track the most recent session date for LastPlayed.
		// Tracearr may return ISO 8601 timestamps; gracefully ignore
		// unparseable or missing date fields (older Tracearr versions).
		if session.Date != "" {
			if t, err := time.Parse(time.RFC3339, session.Date); err == nil {
				if t.After(agg.lastPlayed) {
					agg.lastPlayed = t
				}
			}
		}
	}

	// Match against *arr items by normalized title
	matched := 0
	for i := range items {
		item := &items[i]

		// Plays are counted per show, as in the other watch history enrichers. A season
		// has the title of its show in ShowTitle.
		showTitle := item.ShowTitle
		if item.Type == MediaTypeShow {
			showTitle = item.Title
		}
		key := strings.ToLower(strings.TrimSpace(showTitle))
		if key == "" {
			key = fmt.Sprintf("%s|%d", strings.ToLower(strings.TrimSpace(item.Title)), item.Year)
		}

		if agg, ok := titleMap[key]; ok {
			item.PlayCount = agg.playCount
			if !agg.lastPlayed.IsZero() {
				t := agg.lastPlayed
				item.LastPlayed = &t
			}
			users := make([]string, 0, len(agg.users))
			for u := range agg.users {
				users = append(users, u)
			}
			if len(users) > 0 {
				item.WatchedByUsers = users
			}
			matched++
		}
	}

	logEnrichmentResult("Tracearr Watch History", len(items), len(titleMap), matched,
		"sessions", len(history))
	return nil
}

// Verify TracearrEnricher satisfies Enricher at compile time.
var _ Enricher = (*TracearrEnricher)(nil)

// RegisterTracearrEnrichers scans connectors for TracearrClient instances and
// adds TracearrEnricher to the pipeline. Called separately because Tracearr
// doesn't implement WatchDataProvider (it uses the Public API's session history
// with title-based matching instead of TMDb ID matching).
func RegisterTracearrEnrichers(pipeline *EnrichmentPipeline, registry *IntegrationRegistry) {
	for id := range registry.Connectors() {
		if tracearr, ok := registry.TracearrClient(id); ok {
			pipeline.Add(NewTracearrEnricher(tracearr))
			slog.Debug("Added TracearrEnricher to pipeline", "component", "enrichment",
				"integrationID", id)
		}
	}
}
