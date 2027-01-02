package integrations

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PlexClient implements Connectable, WatchDataProvider, and WatchlistProvider for Plex Media Server.
// PlexClient intentionally does NOT implement MediaSource — only *arr integrations (which also
// implement MediaDeleter and DiskReporter) should provide media items to the evaluation pool.
//
// Per-cycle caching: getMediaItems() fetches the full Plex library once per client
// instance and caches the result. Since BuildIntegrationRegistry() creates new client
// instances each poll cycle, the cache is naturally cycle-scoped and requires no
// explicit reset. This eliminates ~16 redundant Plex API calls per cycle where
// multiple enrichers (watch data, collections, TMDb mapping) each independently
// fetched the same library data.
type PlexClient struct {
	URL   string
	Token string `json:"-"` // X-Plex-Token

	// Per-cycle library cache. Populated on first call to getMediaItems(),
	// reused by all subsequent callers within the same poll cycle.
	cachedItems    []MediaItem
	cachedItemsErr error
	cacheOnce      sync.Once
}

// NewPlexClient creates a new Plex media server API client.
func NewPlexClient(url, token string) *PlexClient {
	return &PlexClient{
		URL:   strings.TrimRight(url, "/"),
		Token: token,
	}
}

func (p *PlexClient) doRequest(endpoint string) ([]byte, error) {
	sep := "?"
	if strings.Contains(endpoint, "?") {
		sep = "&"
	}
	fullURL := p.URL + endpoint + sep + "X-Plex-Token=" + p.Token
	return DoAPIRequest(fullURL, "Accept", "application/json")
}

// TestConnection verifies the Plex server is reachable and the token is valid. It asks
// for the libraries, because Plex answers /identity even without a valid token.
func (p *PlexClient) TestConnection() error {
	_, err := p.doRequest("/library/sections")
	return err
}

// plexLibraryResponse maps /library/sections response
type plexLibraryResponse struct {
	MediaContainer struct {
		Directory []struct {
			Key   string `json:"key"`
			Title string `json:"title"`
			Type  string `json:"type"` // movie, show, artist
		} `json:"Directory"`
	} `json:"MediaContainer"`
}

// plexMediaResponse maps /library/sections/{key}/all response
type plexMediaResponse struct {
	MediaContainer struct {
		Metadata []plexMetadata `json:"Metadata"`
	} `json:"MediaContainer"`
}

// plexSearchResponse maps /hubs/search response
type plexSearchResponse struct {
	MediaContainer struct {
		Hub []struct {
			Metadata []plexMetadata `json:"Metadata"`
		} `json:"Hub"`
	} `json:"MediaContainer"`
}

// plexLabelResponse maps /library/sections/{key}/label response
type plexLabelResponse struct {
	MediaContainer struct {
		Directory []plexLabel `json:"Directory"`
	} `json:"MediaContainer"`
}

type plexLabel struct {
	Key   string `json:"key"`
	Title string `json:"title"`
}

// plexMetadata is an item of a library. Plex leaves out its labels here, see
// GetLabelMemberships.
type plexMetadata struct {
	RatingKey        string       `json:"ratingKey"`
	Title            string       `json:"title"`
	ParentTitle      string       `json:"parentTitle,omitempty"`
	GrandparentTitle string       `json:"grandparentTitle,omitempty"`
	GrandparentKey   string       `json:"grandparentRatingKey,omitempty"` // The show of an episode
	Year             int          `json:"year"`
	Type             string       `json:"type"` // movie, show, season, episode
	AudienceRating   float64      `json:"audienceRating"`
	Rating           float64      `json:"rating"`
	Ratings          []plexRating `json:"Rating,omitempty"` // Plex rating array; exact tag so it does not collide with rating
	ViewCount        int          `json:"viewCount"`
	LastViewedAt     int64        `json:"lastViewedAt"`
	AddedAt          int64        `json:"addedAt"`
	Duration         int64        `json:"duration"`
	GUID             string       `json:"guid"`           // Primary GUID (e.g. "plex://movie/...")
	GUIDs            []plexGUID   `json:"Guid,omitempty"` // Additional GUIDs including TMDb references
	Genre            []struct {
		Tag string `json:"tag"`
	} `json:"Genre"`
	Collection []struct {
		Tag string `json:"tag"`
	} `json:"Collection"`
	Media []struct {
		Part []struct {
			File string `json:"file"`
			Size int64  `json:"size"`
		} `json:"Part"`
	} `json:"Media"`
	Index     int `json:"index,omitempty"`     // season/episode number
	LeafCount int `json:"leafCount,omitempty"` // episode count (for shows/seasons)
}

// plexGUID represents a GUID entry from the Plex API.
type plexGUID struct {
	ID string `json:"id"` // e.g. "tmdb://12345", "imdb://tt1234567", "tvdb://54321"
}

// plexRating is the PascalCase Rating array Plex emits next to the scalar
// rating field. encoding/json matches keys case-insensitively, so this type
// must be tagged `Rating` or the array decodes into Rating float64 and the
// whole MediaContainer fails.
type plexRating struct {
	Image string  `json:"image"`
	Value float64 `json:"value"`
	Type  string  `json:"type"`
}

// plexHistoryResponse maps /status/sessions/history/all response.
// The Plex history API returns individual play events for all users (admin token required).
// Pagination is controlled via X-Plex-Container-Start and X-Plex-Container-Size query params.
type plexHistoryResponse struct {
	MediaContainer struct {
		Size      int                `json:"size"`      // Number of entries in this page
		TotalSize int                `json:"totalSize"` // Total number of history entries
		Metadata  []plexHistoryEntry `json:"Metadata"`
	} `json:"MediaContainer"`
}

// plexHistoryEntry represents a single play event from Plex session history. Plex leaves
// out the keys of media that is no longer in its libraries.
type plexHistoryEntry struct {
	RatingKey      string `json:"ratingKey"`
	GrandparentKey string `json:"grandparentKey"` // The show of an episode, such as "/library/metadata/123"
	Type           string `json:"type"`           // movie, episode, track
	ViewedAt       int64  `json:"viewedAt"`       // Unix epoch timestamp
	AccountID      int    `json:"accountID"`
}

// plexAccountsResponse maps /accounts response for resolving account IDs to usernames.
type plexAccountsResponse struct {
	MediaContainer struct {
		Account []plexAccount `json:"Account"`
	} `json:"MediaContainer"`
}

// plexAccount represents a Plex managed/shared user account.
type plexAccount struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// plexHistoryPageSize controls the number of history entries per API request in
// fetchAllHistory(). 1000 is a good balance — small enough to keep individual
// response sizes manageable, large enough to minimize round trips. A typical
// server has 1,000–50,000 total history entries = 1–50 API calls.
const plexHistoryPageSize = 1000

// plexTMDbIDRegex matches TMDb IDs in Plex GUID strings like "tmdb://12345".
var plexTMDbIDRegex = regexp.MustCompile(`^tmdb://(\d+)$`)

// plexExtractTMDbID extracts the TMDb ID from a Plex item's GUIDs array.
// Plex stores GUIDs as "tmdb://12345", "imdb://tt1234567", etc.
// Returns 0 if no TMDb GUID is found. Use plexTMDbKey to match items.
func plexExtractTMDbID(guids []plexGUID) int {
	for _, g := range guids {
		matches := plexTMDbIDRegex.FindStringSubmatch(g.ID)
		if len(matches) == 2 {
			id, err := strconv.Atoi(matches[1])
			if err == nil {
				return id
			}
		}
	}
	return 0
}

// plexTMDbKey returns the TMDb key of a Plex item. It is zero for anything but movies
// and shows, because seasons and episodes have IDs of their own.
func plexTMDbKey(m plexMetadata) TMDbKey {
	return NewTMDbKey(MediaType(m.Type), plexExtractTMDbID(m.GUIDs))
}

// getMediaItems returns all movies, shows, and seasons from all Plex libraries.
// Results are cached for the lifetime of this PlexClient instance (one poll cycle).
// This method is unexported to prevent PlexClient from satisfying the MediaSource interface.
// Only *arr integrations should implement MediaSource. Internal callers (GetBulkWatchData,
// GetCollectionMemberships, GetTMDbToRatingKeyMap, GetCollectionNames) all share the same
// cached result.
func (p *PlexClient) getMediaItems() ([]MediaItem, error) {
	p.cacheOnce.Do(func() {
		p.cachedItems, p.cachedItemsErr = p.fetchMediaItems()
	})
	return p.cachedItems, p.cachedItemsErr
}

// fetchMediaItems performs the actual HTTP calls to fetch all movies, shows, and
// seasons from all Plex libraries. Called once per cycle via getMediaItems().
func (p *PlexClient) fetchMediaItems() ([]MediaItem, error) {
	libs, err := p.videoLibraries()
	if err != nil {
		return nil, err
	}

	var items []MediaItem
	for _, lib := range libs {
		metadata, err := p.fetchLibraryItems(lib, "")
		if err != nil {
			return nil, err
		}
		for _, m := range metadata {
			item := plexMetadataToMediaItem(m)
			if item != nil {
				items = append(items, *item)
			}
		}
	}

	return items, nil
}

// videoLibraries returns the movie and show libraries.
func (p *PlexClient) videoLibraries() ([]PlexLibrarySection, error) {
	sections, err := p.GetLibrarySections()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(sections, func(lib PlexLibrarySection) bool {
		return lib.Type != string(MediaTypeMovie) && lib.Type != string(MediaTypeShow)
	}), nil
}

// fetchLibraryItems returns the movies or shows of a library. With a label key, it
// returns only those with that label.
func (p *PlexClient) fetchLibraryItems(lib PlexLibrarySection, labelKey string) ([]plexMetadata, error) {
	// includeGuids=1 is required for TMDb ID extraction
	endpoint := fmt.Sprintf("/library/sections/%s/all?includeGuids=1", lib.Key)
	if labelKey != "" {
		endpoint += "&label=" + url.QueryEscape(labelKey)
	}
	body, err := p.doRequest(endpoint)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch library %q: %w", lib.Title, err)
	}

	var media plexMediaResponse
	if err := json.Unmarshal(body, &media); err != nil {
		return nil, fmt.Errorf("failed to parse library %q: %w", lib.Title, err)
	}
	return media.MediaContainer.Metadata, nil
}

// fetchLabels returns the labels that Plex names for a library. Some may not be on any
// of its items.
func (p *PlexClient) fetchLabels(lib PlexLibrarySection) ([]plexLabel, error) {
	body, err := p.doRequest(fmt.Sprintf("/library/sections/%s/label", lib.Key))
	if err != nil {
		return nil, fmt.Errorf("failed to fetch labels of library %q: %w", lib.Title, err)
	}

	var labels plexLabelResponse
	if err := json.Unmarshal(body, &labels); err != nil {
		return nil, fmt.Errorf("failed to parse labels of library %q: %w", lib.Title, err)
	}
	return slices.DeleteFunc(labels.MediaContainer.Directory, func(label plexLabel) bool {
		return strings.TrimSpace(label.Title) == ""
	}), nil
}

func plexMetadataToMediaItem(m plexMetadata) *MediaItem {
	// Calculate total file size from all media parts
	var totalSize int64
	var filePath string
	for _, media := range m.Media {
		for _, part := range media.Part {
			totalSize += part.Size
			if filePath == "" {
				filePath = part.File
			}
		}
	}

	// Build genre string
	genres := make([]string, 0, len(m.Genre))
	for _, g := range m.Genre {
		genres = append(genres, g.Tag)
	}

	// Build collections list
	collections := make([]string, 0, len(m.Collection))
	for _, c := range m.Collection {
		collections = append(collections, c.Tag)
	}

	// Pick best rating
	rating := m.AudienceRating
	if rating == 0 {
		rating = m.Rating
	}

	// Convert timestamps
	var lastPlayed *time.Time
	if m.LastViewedAt > 0 {
		t := time.Unix(m.LastViewedAt, 0)
		lastPlayed = &t
	}

	var addedAt *time.Time
	if m.AddedAt > 0 {
		t := time.Unix(m.AddedAt, 0)
		addedAt = &t
	}

	var mediaType MediaType
	switch MediaType(m.Type) { //nolint:exhaustive // Plex only returns movie, show, season, and episode types
	case MediaTypeMovie:
		mediaType = MediaTypeMovie
	case MediaTypeShow:
		mediaType = MediaTypeShow
	case MediaTypeSeason:
		mediaType = MediaTypeSeason
	case MediaTypeEpisode:
		mediaType = MediaTypeEpisode
	default:
		return nil
	}

	item := &MediaItem{
		ExternalID:  m.RatingKey,
		Type:        mediaType,
		Title:       m.Title,
		Year:        m.Year,
		TMDbID:      plexTMDbKey(m).ID,
		SizeBytes:   totalSize,
		Path:        filePath,
		Rating:      rating,
		Genre:       strings.Join(genres, ", "),
		PlayCount:   m.ViewCount,
		LastPlayed:  lastPlayed,
		AddedAt:     addedAt,
		Collections: collections,
	}

	// Show/season specifics
	if m.Type == "season" {
		item.SeasonNumber = m.Index
		item.EpisodeCount = m.LeafCount
		item.ShowTitle = m.ParentTitle
	}

	return item
}

// GetLibrarySections returns the library sections for display purposes
func (p *PlexClient) GetLibrarySections() ([]PlexLibrarySection, error) {
	body, err := p.doRequest("/library/sections")
	if err != nil {
		return nil, err
	}

	var libs plexLibraryResponse
	if err := json.Unmarshal(body, &libs); err != nil {
		return nil, fmt.Errorf("failed to parse library sections: %w", err)
	}

	sections := make([]PlexLibrarySection, len(libs.MediaContainer.Directory))
	for i, d := range libs.MediaContainer.Directory {
		sections[i] = PlexLibrarySection{
			Key:   d.Key,
			Title: d.Title,
			Type:  d.Type,
		}
	}
	return sections, nil
}

// PlexLibrarySection represents a Plex library section
type PlexLibrarySection struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	Type  string `json:"type"`
}

// errHistoryRefused means that the token may not read the plays of all users.
var errHistoryRefused = errors.New("plex refuses access to the history")

// fetchAccounts retrieves the account ID → username mapping from the Plex server.
// The map is empty if the token may not read the accounts. Callers then use the numeric
// account IDs in WatchedByUsers.
func (p *PlexClient) fetchAccounts() (map[int]string, error) {
	body, err := p.doRequest("/accounts")
	if isRefused(err) {
		slog.Warn("Plex refuses access to the accounts, using their IDs instead of names",
			"component", "plex", "error", err)
		return map[int]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("plex accounts: %w", err)
	}

	var resp plexAccountsResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("plex accounts parse: %w", err)
	}

	accounts := make(map[int]string, len(resp.MediaContainer.Account))
	for _, a := range resp.MediaContainer.Account {
		if a.Name != "" {
			accounts[a.ID] = a.Name
		}
	}
	return accounts, nil
}

// fetchAllHistory fetches the complete play history from Plex in paginated chunks.
// Uses GET /status/sessions/history/all which returns play events for ALL users
// when called with an admin token. Pagination uses X-Plex-Container-Start and
// X-Plex-Container-Size query parameters.
//
// It returns errHistoryRefused if the token may not read the history, and another error
// if any page fails. Media whose plays are missing would look unwatched.
func (p *PlexClient) fetchAllHistory() ([]plexHistoryEntry, error) {
	var allEntries []plexHistoryEntry
	start := 0

	for {
		endpoint := fmt.Sprintf(
			"/status/sessions/history/all?X-Plex-Container-Start=%d&X-Plex-Container-Size=%d",
			start, plexHistoryPageSize,
		)
		body, err := p.doRequest(endpoint)
		if start == 0 && isRefused(err) {
			return nil, fmt.Errorf("%w: %w", errHistoryRefused, err)
		}
		if err != nil {
			return nil, fmt.Errorf("plex history: %w", err)
		}

		var resp plexHistoryResponse
		if err := json.Unmarshal(body, &resp); err != nil {
			return nil, fmt.Errorf("plex history parse: %w", err)
		}

		allEntries = append(allEntries, resp.MediaContainer.Metadata...)

		// Stop when all records have been fetched or the page was empty
		if resp.MediaContainer.TotalSize > 0 && len(allEntries) >= resp.MediaContainer.TotalSize {
			break
		}
		if len(resp.MediaContainer.Metadata) == 0 {
			break
		}
		start += len(resp.MediaContainer.Metadata)
	}

	return allEntries, nil
}

// GetBulkWatchData returns a map of TMDb ID to watch data aggregated across ALL
// Plex users. Uses /status/sessions/history/all (admin-only) as the primary source,
// falling back to per-token viewCount from library metadata if Plex refuses access to
// the history (e.g., non-admin token or older Plex server).
//
// The history-based path provides correct multi-user play counts, per-user tracking
// (WatchedByUsers), and accurate LastPlayed timestamps. The fallback path only returns
// the token owner's watch data (the pre-fix behavior).
func (p *PlexClient) GetBulkWatchData() (map[TMDbKey]*WatchData, error) {
	items, err := p.getMediaItems()
	if err != nil {
		return nil, fmt.Errorf("failed to fetch Plex items for watch data: %w", err)
	}

	// Build ratingKey → TMDb ID reverse map and TMDb ID → AddedAt map
	// from cached library metadata. The ratingKey map translates Plex-native
	// ratingKeys in history entries to TMDb IDs for matching. The AddedAt map
	// bridges the media server's library date to WatchData for the enrichment pipeline.
	ratingKeyToTMDb := make(map[string]TMDbKey)
	tmdbAddedAt := make(map[TMDbKey]*time.Time)
	for _, item := range items {
		key := item.TMDbKey()
		if key.IsZero() {
			continue
		}
		if item.ExternalID != "" {
			ratingKeyToTMDb[item.ExternalID] = key
		}
		if item.AddedAt != nil {
			tmdbAddedAt[key] = item.AddedAt
		}
	}

	// Primary path: fetch all-user history from /status/sessions/history/all
	history, err := p.fetchAllHistory()
	if errors.Is(err, errHistoryRefused) {
		slog.Warn("Plex refuses access to the history, using only the plays of the token's owner",
			"component", "plex", "error", err)
		return p.getBulkWatchDataFallback(items)
	}
	if err != nil {
		return nil, err
	}
	if len(history) == 0 {
		// Empty history is valid (new server, no plays yet) — don't fall back,
		// return zero-count entries for all library items.
		return p.buildEmptyWatchData(items), nil
	}

	// Fetch account ID → username mapping for WatchedByUsers
	accounts, err := p.fetchAccounts()
	if err != nil {
		return nil, err
	}

	// Aggregate history entries by effective ratingKey.
	// Movies: use ratingKey directly.
	// Episodes: use the ratingKey of the show, so that all episode watches count
	//           for it. Unlike the library, the history only has it as a path.
	type historyAgg struct {
		playCount  int
		lastPlayed int64 // Unix epoch of most recent play
		accountIDs map[int]bool
	}
	aggByKey := make(map[string]*historyAgg)

	for _, entry := range history {
		var key string
		switch MediaType(entry.Type) { //nolint:exhaustive // History only contains movie, episode, track types
		case MediaTypeEpisode:
			key = strings.TrimPrefix(entry.GrandparentKey, "/library/metadata/")
		default:
			key = entry.RatingKey
		}
		if key == "" {
			continue
		}

		agg, ok := aggByKey[key]
		if !ok {
			agg = &historyAgg{accountIDs: make(map[int]bool)}
			aggByKey[key] = agg
		}
		agg.playCount++
		agg.accountIDs[entry.AccountID] = true
		if entry.ViewedAt > agg.lastPlayed {
			agg.lastPlayed = entry.ViewedAt
		}
	}

	// Map aggregated data to TMDb IDs
	result := make(map[TMDbKey]*WatchData)
	for ratingKey, agg := range aggByKey {
		key, ok := ratingKeyToTMDb[ratingKey]
		if !ok {
			continue
		}

		var lastPlayed *time.Time
		if agg.lastPlayed > 0 {
			t := time.Unix(agg.lastPlayed, 0)
			lastPlayed = &t
		}

		// Resolve account IDs to usernames
		users := make([]string, 0, len(agg.accountIDs))
		for id := range agg.accountIDs {
			if name, ok := accounts[id]; ok {
				users = append(users, name)
			} else {
				users = append(users, fmt.Sprintf("account:%d", id))
			}
		}
		sort.Strings(users)

		data := &WatchData{
			PlayCount:  agg.playCount,
			LastPlayed: lastPlayed,
			Users:      users,
			AddedAt:    tmdbAddedAt[key],
		}
		// Keep entry with highest play count if duplicates (e.g., same TMDb ID
		// mapped from multiple ratingKeys)
		if existing, ok := result[key]; ok {
			if data.PlayCount > existing.PlayCount {
				result[key] = data
			}
		} else {
			result[key] = data
		}
	}

	// Include zero-count entries for library items with no history
	for _, item := range items {
		key := item.TMDbKey()
		if key.IsZero() {
			continue
		}
		if _, ok := result[key]; !ok {
			result[key] = &WatchData{AddedAt: item.AddedAt}
		}
	}

	slog.Info("Plex multi-user watch data aggregated",
		"component", "plex",
		"historyEntries", len(history),
		"uniqueItems", len(aggByKey),
		"tmdbMatched", len(result))

	return result, nil
}

// getBulkWatchDataFallback returns watch data using the per-token-user viewCount
// from library metadata. Used when /status/sessions/history/all is unavailable
// (e.g., non-admin token, older Plex server). This only returns the token owner's
// play counts — not aggregated across all users.
func (p *PlexClient) getBulkWatchDataFallback(items []MediaItem) (map[TMDbKey]*WatchData, error) {
	result := make(map[TMDbKey]*WatchData)
	for _, item := range items {
		key := item.TMDbKey()
		if key.IsZero() {
			continue
		}
		data := &WatchData{
			PlayCount:  item.PlayCount,
			LastPlayed: item.LastPlayed,
			AddedAt:    item.AddedAt,
		}
		// Keep the entry with the highest play count if duplicates
		if existing, ok := result[key]; ok {
			if data.PlayCount > existing.PlayCount {
				result[key] = data
			}
		} else {
			result[key] = data
		}
	}
	return result, nil
}

// buildEmptyWatchData returns zero-count WatchData entries for all library items
// with TMDb IDs. Used when the history endpoint returns zero entries (new server,
// no plays yet) to distinguish "checked and empty" from "didn't check".
func (p *PlexClient) buildEmptyWatchData(items []MediaItem) map[TMDbKey]*WatchData {
	result := make(map[TMDbKey]*WatchData)
	for _, item := range items {
		key := item.TMDbKey()
		if key.IsZero() {
			continue
		}
		if _, ok := result[key]; !ok {
			result[key] = &WatchData{AddedAt: item.AddedAt}
		}
	}
	return result
}

// GetTMDbToRatingKeyMap builds a mapping from TMDb ID to Plex ratingKey by
// scanning all movie and show libraries. This is used by the Tautulli enricher
// to translate TMDb IDs from *arr items into Plex rating keys for per-item
// watch history queries. Built and consumed within a single poll cycle — not cached.
func (p *PlexClient) GetTMDbToRatingKeyMap() (map[TMDbKey]string, error) {
	items, err := p.getMediaItems()
	if err != nil {
		return nil, fmt.Errorf("failed to fetch Plex items for TMDb mapping: %w", err)
	}

	result := make(map[TMDbKey]string)
	for _, item := range items {
		if key := item.TMDbKey(); !key.IsZero() && item.ExternalID != "" {
			result[key] = item.ExternalID
		}
	}
	return result, nil
}

// libraryKeys returns the TMDb keys of all movies and shows by Plex ratingKey.
func (p *PlexClient) libraryKeys() (map[string]TMDbKey, error) {
	items, err := p.getMediaItems()
	if err != nil {
		return nil, fmt.Errorf("failed to fetch Plex items for TMDb keys: %w", err)
	}
	keys := make(map[string]TMDbKey, len(items))
	for _, item := range items {
		if key := item.TMDbKey(); !key.IsZero() {
			keys[item.ExternalID] = key
		}
	}
	return keys, nil
}

// GetOnDeckItems returns a set of TMDb IDs for items on the Plex "On Deck" list.
// On-deck items are those a user has started watching or that are next in a
// series they are watching — a strong signal of active interest.
// Episodes count as their show.
func (p *PlexClient) GetOnDeckItems() (map[TMDbKey]bool, error) {
	// includeGuids=1 is required for TMDb ID extraction, same as library fetch.
	body, err := p.doRequest("/library/onDeck?includeGuids=1")
	if err != nil {
		return nil, fmt.Errorf("failed to fetch Plex on-deck items: %w", err)
	}

	var resp plexMediaResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("failed to parse Plex on-deck response: %w", err)
	}

	// An episode does not tell which show it belongs to on TMDb.
	keys, err := p.libraryKeys()
	if err != nil {
		return nil, err
	}
	result := make(map[TMDbKey]bool)
	for _, m := range resp.MediaContainer.Metadata {
		key := plexTMDbKey(m)
		if MediaType(m.Type) == MediaTypeEpisode {
			key = keys[m.GrandparentKey]
		}
		if !key.IsZero() {
			result[key] = true
		}
	}
	return result, nil
}

// GetCollectionNames returns a sorted, deduplicated list of collection names
// from all Plex libraries. This is used by FetchCollectionValues() to provide
// autocomplete options for collection-based rules without exposing GetMediaItems
// (which would make PlexClient satisfy MediaSource).
func (p *PlexClient) GetCollectionNames() ([]string, error) {
	items, err := p.getMediaItems()
	if err != nil {
		return nil, fmt.Errorf("failed to fetch Plex items for collections: %w", err)
	}

	seen := make(map[string]bool)
	for _, item := range items {
		for _, col := range item.Collections {
			name := strings.TrimSpace(col)
			if name != "" {
				seen[name] = true
			}
		}
	}

	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

// GetWatchlistItems implements WatchlistProvider by returning Plex on-deck items
// keyed by TMDb ID.
func (p *PlexClient) GetWatchlistItems() (map[TMDbKey]bool, error) {
	return p.GetOnDeckItems()
}

// GetCollectionMemberships implements CollectionDataProvider by scanning all
// Plex libraries and building a TMDb ID → collection names map from metadata.
// This bridges Plex collection data onto *arr items via the CollectionEnricher.
func (p *PlexClient) GetCollectionMemberships() (map[TMDbKey][]string, error) {
	items, err := p.getMediaItems()
	if err != nil {
		return nil, fmt.Errorf("failed to fetch Plex items for collection memberships: %w", err)
	}

	result := make(map[TMDbKey][]string)
	for _, item := range items {
		if key := item.TMDbKey(); !key.IsZero() && len(item.Collections) > 0 {
			result[key] = item.Collections
		}
	}
	return result, nil
}

// GetLabelMemberships implements LabelDataProvider. Plex does not say in the library list
// which labels an item has, so this asks for the items with each label. That bridges Plex
// label data onto *arr items via the LabelEnricher.
func (p *PlexClient) GetLabelMemberships() (map[TMDbKey][]string, error) {
	libs, err := p.videoLibraries()
	if err != nil {
		return nil, fmt.Errorf("failed to fetch Plex libraries for label memberships: %w", err)
	}

	result := make(map[TMDbKey][]string)
	for _, lib := range libs {
		labels, err := p.fetchLabels(lib)
		if err != nil {
			return nil, err
		}
		for _, label := range labels {
			if label.Key == "" { // Or every item of the library would seem to have it
				return nil, fmt.Errorf("plex gave no key for label %q", label.Title)
			}
			items, err := p.fetchLibraryItems(lib, label.Key)
			if err != nil {
				return nil, fmt.Errorf("label %q: %w", label.Title, err)
			}
			for _, item := range items {
				key := plexTMDbKey(item)
				// The same movie can be in several libraries with other labels in each.
				if !key.IsZero() && !slices.Contains(result[key], label.Title) {
					result[key] = append(result[key], label.Title)
				}
			}
		}
	}
	return result, nil
}

// GetLabelNames returns a sorted, deduplicated list of label names from all
// Plex libraries. Used by FetchLabelValues() for rule value autocomplete.
func (p *PlexClient) GetLabelNames() ([]string, error) {
	libs, err := p.videoLibraries()
	if err != nil {
		return nil, fmt.Errorf("failed to fetch Plex libraries for label names: %w", err)
	}

	names := []string{}
	for _, lib := range libs {
		labels, err := p.fetchLabels(lib)
		if err != nil {
			return nil, err
		}
		for _, label := range labels {
			names = append(names, strings.TrimSpace(label.Title))
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// doRequestWithMethod creates an HTTP request with a custom method (PUT, POST)
// and appends the Plex token as a query parameter. Used for label management.
func (p *PlexClient) doRequestWithMethod(method, endpoint string) error {
	sep := "?"
	if strings.Contains(endpoint, "?") {
		sep = "&"
	}
	fullURL := p.URL + endpoint + sep + "X-Plex-Token=" + p.Token
	return DoAPIRequestWithBody(method, fullURL, nil, "Accept", "application/json")
}

// plexItemResponse maps /library/metadata/{ratingKey} response
type plexItemResponse struct {
	MediaContainer struct {
		Metadata []struct {
			Type             string `json:"type"`
			LibrarySectionID int    `json:"librarySectionID"`
		} `json:"Metadata"`
	} `json:"MediaContainer"`
}

// plexTypeNumbers are the types that Plex expects in an edit of a library.
var plexTypeNumbers = map[MediaType]int{MediaTypeMovie: 1, MediaTypeShow: 2}

// AddLabel adds a label to a movie or show, identified by its ratingKey.
func (p *PlexClient) AddLabel(itemID string, label string) error {
	return p.editLabels(itemID, "label[0].tag.tag="+url.QueryEscape(label))
}

// RemoveLabel removes a label from a movie or show, identified by its ratingKey.
func (p *PlexClient) RemoveLabel(itemID string, label string) error {
	// Plex splits the value at commas and then decodes each part once more.
	name := strings.ReplaceAll(url.QueryEscape(label), "+", "%20")
	return p.editLabels(itemID, "label[].tag.tag-="+url.QueryEscape(name))
}

// editLabels changes the labels of an item through its library, which keeps its other
// labels. An edit of the item itself replaces them all (#269).
func (p *PlexClient) editLabels(itemID, edit string) error {
	// An edit of the library does not report an item that is gone, but this does.
	body, err := p.doRequest("/library/metadata/" + url.PathEscape(itemID))
	if err != nil {
		return fmt.Errorf("fetch item %s: %w", itemID, err)
	}
	var resp plexItemResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("parse item %s: %w", itemID, err)
	}
	items := resp.MediaContainer.Metadata
	// Without an ID, Plex changes every item of the library.
	if itemID == "" || len(items) != 1 || items[0].LibrarySectionID == 0 {
		return fmt.Errorf("plex does not tell the library of item %q", itemID)
	}
	typeNumber, ok := plexTypeNumbers[MediaType(items[0].Type)]
	if !ok {
		return fmt.Errorf("cannot label item %s, which is a %s", itemID, items[0].Type)
	}
	return p.doRequestWithMethod("PUT", fmt.Sprintf("/library/sections/%d/all?type=%d&id=%s&%s&label.locked=1",
		items[0].LibrarySectionID, typeNumber, url.QueryEscape(itemID), edit))
}

// GetPosterImage downloads the current primary poster for a Plex item.
// Uses /library/metadata/{ratingKey}/thumb to fetch the poster image.
func (p *PlexClient) GetPosterImage(itemID string) ([]byte, string, error) {
	endpoint := fmt.Sprintf("/library/metadata/%s/thumb", url.PathEscape(itemID))
	data, err := p.doRequest(endpoint)
	if err != nil {
		return nil, "", fmt.Errorf("fetch poster: %w", err)
	}
	return data, "image/jpeg", nil
}

// UploadPosterImage uploads a new primary poster to a Plex item.
// Plex requires multipart/form-data with a "file" field to both upload AND select
// the poster as active. A raw body POST only adds the poster to the selection list
// without making it the active poster.
func (p *PlexClient) UploadPosterImage(itemID string, imageData []byte, _ string) error {
	sep := "?"
	endpoint := fmt.Sprintf("/library/metadata/%s/posters", url.PathEscape(itemID))
	if strings.Contains(endpoint, "?") {
		sep = "&"
	}
	fullURL := p.URL + endpoint + sep + "X-Plex-Token=" + p.Token
	return DoMultipartUpload(fullURL, imageData, "file", "poster.jpg", nil)
}

// RestorePosterImage goes back to the poster that Plex found itself. Selecting it locks
// it, so it is unlocked afterwards and Plex can update it again.
func (p *PlexClient) RestorePosterImage(itemID string) error {
	item := "/library/metadata/" + url.PathEscape(itemID)
	if err := p.doRequestWithMethod("PUT", item+"/thumb?url="+url.QueryEscape("default://")); err != nil {
		return err
	}
	return p.doRequestWithMethod("PUT", item+"?thumb.locked=0")
}

// SearchByTMDbID searches Plex for an item matching the given TMDb ID.
// Uses title to narrow the search space via /hubs/search, then verifies
// the TMDb ID in the Guid array of each result. Returns the ratingKey
// of the matched item.
func (p *PlexClient) SearchByTMDbID(title string, key TMDbKey) (string, error) {
	if title == "" || key.IsZero() {
		return "", fmt.Errorf("title and TMDb ID are required for Plex search")
	}

	endpoint := fmt.Sprintf("/hubs/search?query=%s&includeGuids=1&limit=25", url.QueryEscape(title))
	body, err := p.doRequest(endpoint)
	if err != nil {
		return "", fmt.Errorf("plex search: %w", err)
	}

	// Plex search returns hubs containing metadata arrays
	var resp plexSearchResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", fmt.Errorf("plex search unmarshal: %w", err)
	}

	for _, hub := range resp.MediaContainer.Hub {
		for _, m := range hub.Metadata {
			if plexTMDbKey(m) == key {
				return m.RatingKey, nil
			}
		}
	}

	return "", fmt.Errorf("plex search: no item found for TMDb %s", key)
}

// Verify PlexClient satisfies capability interfaces at compile time.
// Note: PlexClient intentionally does NOT implement MediaSource — only *arr integrations should.
var _ Connectable = (*PlexClient)(nil)
var _ WatchDataProvider = (*PlexClient)(nil)
var _ WatchlistProvider = (*PlexClient)(nil)
var _ CollectionDataProvider = (*PlexClient)(nil)
var _ LabelDataProvider = (*PlexClient)(nil)
var _ LabelManager = (*PlexClient)(nil)
var _ PosterManager = (*PlexClient)(nil)
var _ NativeIDSearcher = (*PlexClient)(nil)
