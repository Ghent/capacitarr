package integrations

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testTracearrAPIKey = "test-key"

func TestTracearrClient_TestConnection_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/public/health" {
			t.Errorf("Unexpected path: %s", r.URL.Path)
		}
		// Verify Bearer token auth
		auth := r.Header.Get("Authorization")
		if auth != "Bearer "+testTracearrAPIKey {
			t.Errorf("Expected Bearer auth, got %q", auth)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","version":"1.5.0"}`))
	}))
	defer srv.Close()

	client := NewTracearrClient(srv.URL, testTracearrAPIKey)
	if err := client.TestConnection(); err != nil {
		t.Fatalf("TestConnection should succeed: %v", err)
	}
}

func TestTracearrClient_TestConnection_Unauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	client := NewTracearrClient(srv.URL, "bad-key")
	err := client.TestConnection()
	if err == nil {
		t.Fatal("TestConnection should fail with 401")
	}
	if !strings.Contains(err.Error(), "trr_pub_") {
		t.Errorf("Error should mention trr_pub_ prefix, got: %v", err)
	}
}

func TestTracearrClient_TestConnection_InvalidURL(t *testing.T) {
	client := NewTracearrClient("http://127.0.0.1:1", testTracearrAPIKey)
	err := client.TestConnection()
	if err == nil {
		t.Fatal("TestConnection should fail with connection refused")
	}
}

func TestTracearrClient_GetWatchHistory_Success(t *testing.T) {
	callCount := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/public/history" {
			t.Errorf("Unexpected path: %s", r.URL.Path)
		}
		callCount++
		w.Header().Set("Content-Type", "application/json")

		switch mediaType := r.URL.Query().Get("mediaType"); mediaType {
		case "movie":
			_, _ = w.Write([]byte(`{
				"data": [
					{
						"mediaTitle": "Serenity",
						"showTitle": "",
						"mediaType": "movie",
						"year": 2005,
						"watched": true,
						"durationMs": 7200000,
						"user": {"username": "mal"}
					},
					{
						"mediaTitle": "Serenity",
						"showTitle": "",
						"mediaType": "movie",
						"year": 2005,
						"watched": true,
						"durationMs": 7200000,
						"user": {"username": "wash"}
					}
				],
				"meta": {"total": 2, "page": 1, "pageSize": 100}
			}`))
		case "episode":
			_, _ = w.Write([]byte(`{
				"data": [
					{
						"mediaTitle": "Out of Gas",
						"showTitle": "Firefly",
						"mediaType": "episode",
						"year": 2002,
						"watched": true,
						"durationMs": 2700000,
						"user": {"username": "kaylee"}
					}
				],
				"meta": {"total": 1, "page": 1, "pageSize": 100}
			}`))
		}
	}))
	defer srv.Close()

	client := NewTracearrClient(srv.URL, testTracearrAPIKey)
	history, err := client.GetWatchHistory()
	if err != nil {
		t.Fatalf("GetWatchHistory should succeed: %v", err)
	}

	if len(history) != 3 {
		t.Fatalf("Expected 3 history items (2 movies + 1 episode), got %d", len(history))
	}

	// Verify movie items
	movieCount := 0
	for _, item := range history {
		if item.MediaType == "movie" && item.MediaTitle == "Serenity" {
			movieCount++
		}
	}
	if movieCount != 2 {
		t.Errorf("Expected 2 Serenity movie sessions, got %d", movieCount)
	}

	// Verify episode item
	episodeFound := false
	for _, item := range history {
		if item.MediaType == "episode" && item.ShowTitle == "Firefly" {
			episodeFound = true
		}
	}
	if !episodeFound {
		t.Error("Expected Firefly episode session")
	}
}

func TestTracearrClient_GetWatchHistory_EmptyResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data": [], "meta": {"total": 0, "page": 1, "pageSize": 100}}`))
	}))
	defer srv.Close()

	client := NewTracearrClient(srv.URL, testTracearrAPIKey)
	history, err := client.GetWatchHistory()
	if err != nil {
		t.Fatalf("GetWatchHistory should succeed: %v", err)
	}
	if len(history) != 0 {
		t.Errorf("Expected 0 history items, got %d", len(history))
	}
}

func TestTracearrClient_GetWatchHistory_MalformedJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{not valid json`))
	}))
	defer srv.Close()

	client := NewTracearrClient(srv.URL, testTracearrAPIKey)
	_, err := client.GetWatchHistory()
	if err == nil {
		t.Fatal("GetWatchHistory should fail with malformed JSON")
	}
}

// fakeTracearr serves a history of total episode plays, newest first, in the format
// of Tracearr's public API. change may alter an answer before it is sent.
type fakeTracearr struct {
	total    int
	change   func(page int, answer map[string]any)
	requests int // for episode plays
}

func (f *fakeTracearr) client(t *testing.T) *TracearrClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		size, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))
		plays, count := []map[string]any{}, 0
		if r.URL.Query().Get("mediaType") == "episode" {
			count = f.total
			f.requests++
		}
		for i := (page - 1) * size; i < min(page*size, count); i++ {
			plays = append(plays, map[string]any{
				"id": fmt.Sprintf("play-%d", f.total-i), "mediaType": "episode", "mediaTitle": "Out of Gas",
				"showTitle": "Firefly", "seasonNumber": 1, "episodeNumber": 8, "year": nil,
				"startedAt": "2026-03-10T14:00:00.000Z", "stoppedAt": nil, "durationMs": 2700000,
				"watched": true, "user": map[string]any{"username": "kaylee"},
			})
		}
		answer := map[string]any{"data": plays, "meta": map[string]any{"total": count, "page": page, "pageSize": size}}
		if f.change != nil && count > 0 {
			f.change(page, answer)
		}
		_ = json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(srv.Close)
	client := NewTracearrClient(srv.URL, testTracearrAPIKey)
	client.interval = 0
	return client
}

// Tracearr refuses more than 1,000 requests per minute, which would fail the whole history.
func TestTracearrClient_GetWatchHistory_LimitsRequests(t *testing.T) {
	client := (&fakeTracearr{total: 250}).client(t)
	client.interval = NewTracearrClient("", "").interval
	if perMinute := time.Minute / client.interval; perMinute != 500 {
		t.Errorf("Expected at most 500 requests per minute, got %d", perMinute)
	}

	start := time.Now()
	if _, err := client.GetWatchHistory(); err != nil {
		t.Fatalf("GetWatchHistory should succeed: %v", err)
	}
	// One request for movies and three for episodes.
	if took, want := time.Since(start), 3*client.interval; took < want {
		t.Errorf("Expected 4 requests to take at least %s, took %s", want, took)
	}
}

func TestTracearrClient_GetWatchHistory_ReadsEveryPage(t *testing.T) {
	history, err := (&fakeTracearr{total: 250}).client(t).GetWatchHistory()
	if err != nil {
		t.Fatalf("GetWatchHistory should succeed: %v", err)
	}
	if len(history) != 250 {
		t.Errorf("Expected all 250 plays, got %d", len(history))
	}
}

// A play that starts while the pages are read moves the others back, so the last play
// of one page is also the first of the next. The new play itself is read by the next run.
func TestTracearrClient_GetWatchHistory_PlayStartsWhileReading(t *testing.T) {
	fake := &fakeTracearr{total: 250}
	fake.change = func(page int, _ map[string]any) {
		if page == 1 && fake.requests == 1 {
			fake.total++
		}
	}
	client := fake.client(t)
	client.RememberHistory(&TracearrHistory{})

	for run, want := range []struct{ plays, requests int }{{250, 3}, {251, 4}} {
		history, err := client.GetWatchHistory()
		if err != nil {
			t.Fatalf("GetWatchHistory should succeed: %v", err)
		}
		ids := make(map[string]bool)
		for _, play := range history {
			ids[play.ID] = true
		}
		if len(history) != want.plays || len(ids) != want.plays {
			t.Errorf("run %d: expected %d different plays, got %d plays with %d IDs", run+1, want.plays, len(history), len(ids))
		}
		if fake.requests != want.requests {
			t.Errorf("run %d: expected %d requests so far, got %d", run+1, want.requests, fake.requests)
		}
	}
}

// Part of the history would make watched media look unwatched.
func TestTracearrClient_GetWatchHistory_RefusesAnIncompleteHistory(t *testing.T) {
	for name, change := range map[string]func(page int, answer map[string]any){
		"no total": func(_ int, answer map[string]any) { delete(answer, "meta") },
		"empty page": func(page int, answer map[string]any) {
			if page == 2 {
				answer["data"] = []map[string]any{}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			if history, err := (&fakeTracearr{total: 250, change: change}).client(t).GetWatchHistory(); err == nil {
				t.Errorf("Expected an error, got %d plays", len(history))
			}
		})
	}
}

func TestTracearrClient_RememberHistory(t *testing.T) {
	remembered := &TracearrHistory{}
	fake := &fakeTracearr{total: 250}
	client := fake.client(t)
	client.RememberHistory(remembered)

	read := func(step string, wantPlays, wantRequests int) {
		t.Helper()
		fake.requests = 0
		history, err := client.GetWatchHistory()
		if err != nil {
			t.Fatalf("%s: GetWatchHistory should succeed: %v", step, err)
		}
		ids := make(map[string]bool)
		for _, play := range history {
			ids[play.ID] = true
		}
		if len(history) != wantPlays || len(ids) != wantPlays {
			t.Errorf("%s: expected %d different plays, got %d plays with %d IDs", step, wantPlays, len(history), len(ids))
		}
		if fake.requests != wantRequests {
			t.Errorf("%s: expected %d requests, got %d", step, wantRequests, fake.requests)
		}
	}

	read("first run", 250, 3)
	read("nothing new", 250, 1)
	fake.total = 252
	read("two new plays", 252, 1)
	fake.total = 402
	read("more new plays than fit on a page", 402, 2)
	fake.total = 400
	read("plays were deleted", 400, 1+4)

	fake.change = func(_ int, answer map[string]any) { delete(answer, "meta") }
	if _, err := client.GetWatchHistory(); err == nil {
		t.Error("Expected an error instead of the remembered plays when Tracearr cannot be read")
	}
	fake.change = nil
	read("Tracearr works again", 400, 1)

	plays := remembered.plays[MediaTypeEpisode]
	plays.readAt = plays.readAt.Add(-tracearrRereadAfter)
	remembered.plays[MediaTypeEpisode] = plays
	read("the remembered plays are old", 400, 4)

	client.APIKey = "another-key"
	read("another API key", 400, 4)
}
