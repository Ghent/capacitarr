package integrations

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// TracearrClient provides access to the Tracearr Public API for unified
// media server analytics. Tracearr is a self-hosted monitoring platform that
// supports Plex, Jellyfin, and Emby from a single instance — effectively
// replacing both Tautulli (Plex-only) and Jellystat (Jellyfin-only).
//
// Authentication uses Bearer tokens: `Authorization: Bearer trr_pub_<token>`.
// Tokens are generated in Tracearr Settings and require the `owner` role.
//
// The Public API lives under /api/v1/public/ (distinct from the internal
// session-authenticated API at /api/v1/stats/). All Capacitarr calls use
// the public API exclusively.
type TracearrClient struct {
	URL    string
	APIKey string `json:"-"` // Tracearr Public API key (must start with trr_pub_)

	history  *TracearrHistory // plays from earlier runs
	interval time.Duration    // least time between two history requests
}

// NewTracearrClient creates a new Tracearr API client.
func NewTracearrClient(url, apiKey string) *TracearrClient {
	return &TracearrClient{
		URL:    strings.TrimRight(url, "/"),
		APIKey: apiKey,

		history:  &TracearrHistory{},
		interval: time.Minute / tracearrRequestsPerMinute,
	}
}

// doRequest executes a Tracearr API call using Bearer token authentication.
func (t *TracearrClient) doRequest(endpoint string) ([]byte, error) {
	fullURL := t.URL + endpoint
	return DoAPIRequest(fullURL, "Authorization", "Bearer "+t.APIKey)
}

// TestConnection verifies the Tracearr URL and API key are valid by calling
// the public health endpoint. On 401, returns a descriptive error about the
// API key format requirement.
func (t *TracearrClient) TestConnection() error {
	body, err := t.doRequest("/api/v1/public/health")
	if err != nil {
		if strings.Contains(err.Error(), "unauthorized") {
			return fmt.Errorf("tracearr auth failed (check your API key — generate a Public API key in Tracearr Settings, it must start with trr_pub_)")
		}
		return err
	}

	// Verify we got a valid JSON response with status field
	var result struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return fmt.Errorf("failed to parse Tracearr response: %w", err)
	}

	return nil
}

// tracearrPageSize is the most plays that Tracearr returns per request.
const tracearrPageSize = 100

// tracearrRequestsPerMinute limits how fast the history is read. Tracearr refuses
// more than 1,000 requests per minute, and one refused request fails the whole history.
const tracearrRequestsPerMinute = 500

// tracearrHistoryResponse represents the paginated response from the
// Tracearr Public API /history endpoint.
type tracearrHistoryResponse struct {
	Data []TracearrHistoryItem `json:"data"`
	Meta struct {
		Total *int `json:"total"` // nil if the answer has no total
	} `json:"meta"`
}

// TracearrHistoryItem represents a single play from Tracearr's public
// /history endpoint. The enricher adds up the plays of the same title.
type TracearrHistoryItem struct {
	ID         string    `json:"id"`
	MediaTitle string    `json:"mediaTitle"`
	ShowTitle  string    `json:"showTitle"` // For episodes: the series name
	MediaType  string    `json:"mediaType"` // "movie", "episode", "track", "live"
	Year       flexInt64 `json:"year"`      // Release year, 0 if Tracearr does not know it
	StartedAt  time.Time `json:"startedAt"`
	User       struct {
		Username string `json:"username"`
	} `json:"user"`
}

// tracearrRereadAfter is how long plays are remembered before all of them are
// read again, which picks up plays that changed in Tracearr, such as a new title.
const tracearrRereadAfter = 24 * time.Hour

// TracearrHistory remembers the plays of one Tracearr integration between runs,
// so that only new ones have to be read. A long history takes hundreds of requests.
type TracearrHistory struct {
	mu     sync.Mutex // held while reading, so that two runs never read the same plays at once
	source string     // URL and API key that the plays came from
	plays  map[MediaType]tracearrPlays

	lastRequest time.Time
}

// tracearrPlays is the complete history of one media type, newest first. Runs
// share it, so it is replaced and never changed.
type tracearrPlays struct {
	items  []TracearrHistoryItem
	total  int // number of plays that Tracearr had when the reading started
	readAt time.Time
}

// RememberHistory makes the client read only the plays that are not in history yet.
func (t *TracearrClient) RememberHistory(history *TracearrHistory) {
	t.history = history
}

// GetWatchHistory returns every movie and episode play from the Tracearr
// Public API. It returns an error instead of a part of the history, because
// media whose plays are missing would look unwatched and be deleted sooner.
func (t *TracearrClient) GetWatchHistory() ([]TracearrHistoryItem, error) {
	history := t.history
	history.mu.Lock()
	defer history.mu.Unlock()

	if source := t.URL + " " + t.APIKey; history.source != source {
		history.source, history.plays = source, make(map[MediaType]tracearrPlays)
	}

	var all []TracearrHistoryItem
	for _, mediaType := range []MediaType{MediaTypeMovie, MediaTypeEpisode} {
		plays, err := t.updatePlays(mediaType, history.plays[mediaType])
		if err != nil {
			return nil, err
		}
		history.plays[mediaType] = plays
		all = append(all, plays.items...)
	}
	return all, nil
}

// updatePlays adds the new plays of one media type to the known ones. It reads
// all of them again if the known ones are old or no longer match Tracearr's total,
// for example because plays were deleted or an older history was imported.
func (t *TracearrClient) updatePlays(mediaType MediaType, known tracearrPlays) (tracearrPlays, error) {
	if len(known.items) > 0 && time.Since(known.readAt) < tracearrRereadAfter {
		added, err := t.readPlays(mediaType, known.items)
		if err != nil {
			return tracearrPlays{}, err
		}
		if added.total == known.total+len(added.items) {
			added.items = append(added.items, known.items...)
			added.readAt = known.readAt
			return added, nil
		}
	}
	return t.readPlays(mediaType, nil)
}

// readPlays reads the plays of one media type, newest first, up to the first
// one that is already known.
func (t *TracearrClient) readPlays(mediaType MediaType, known []TracearrHistoryItem) (tracearrPlays, error) {
	plays := tracearrPlays{readAt: time.Now()}
	isKnown := make(map[string]bool, len(known))
	for i := range known {
		isKnown[known[i].ID] = true
	}
	seen := make(map[string]bool)

	for page := 1; ; page++ {
		time.Sleep(t.interval - time.Since(t.history.lastRequest))
		t.history.lastRequest = time.Now()
		body, err := t.doRequest(fmt.Sprintf("/api/v1/public/history?page=%d&pageSize=%d&mediaType=%s", page, tracearrPageSize, mediaType))
		if err != nil {
			return tracearrPlays{}, fmt.Errorf("tracearr %s history, page %d: %w", mediaType, page, err)
		}

		var resp tracearrHistoryResponse
		if err := json.Unmarshal(body, &resp); err != nil {
			return tracearrPlays{}, fmt.Errorf("failed to parse tracearr %s history, page %d: %w", mediaType, page, err)
		}
		if resp.Meta.Total == nil {
			return tracearrPlays{}, fmt.Errorf("tracearr %s history, page %d: the answer has no total", mediaType, page)
		}
		total := *resp.Meta.Total
		if page == 1 {
			// Plays that start later are not in items, but in the totals of later pages.
			plays.total = total
		}

		for _, play := range resp.Data {
			if isKnown[play.ID] {
				return plays, nil
			}
			// A play that starts while the pages are read moves the older ones
			// back, so the next page can repeat plays from this one.
			if play.ID != "" && seen[play.ID] {
				continue
			}
			seen[play.ID] = true
			plays.items = append(plays.items, play)
		}

		if page*tracearrPageSize >= total {
			return plays, nil
		}
		if len(resp.Data) == 0 {
			return tracearrPlays{}, fmt.Errorf("tracearr %s history, page %d: empty, but there should be %d plays", mediaType, page, total)
		}
	}
}

// Verify TracearrClient satisfies capability interfaces at compile time.
// Note: Tracearr uses the TracearrEnricher with a unified rating key → TMDb ID
// map, not the WatchDataProvider interface directly.
var _ Connectable = (*TracearrClient)(nil)
