package integrations

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func movieKey(id int) TMDbKey { return NewTMDbKey(MediaTypeMovie, id) }
func showKey(id int) TMDbKey  { return NewTMDbKey(MediaTypeShow, id) }

func writeJSON(t *testing.T, w http.ResponseWriter, body any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(body); err != nil {
		t.Errorf("write response: %v", err)
	}
}

// serveJSON serves the responses by path and returns the server's URL.
func serveJSON(t *testing.T, responses map[string]string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := responses[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeJSON(t, w, json.RawMessage(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestTMDbKeyOf(t *testing.T) {
	tests := []struct {
		mediaType MediaType
		id        int
		want      TMDbKey
	}{
		{MediaTypeMovie, 500, movieKey(500)},
		{MediaTypeShow, 500, showKey(500)},
		{MediaTypeSeason, 500, showKey(500)},
		{MediaTypeMovie, 0, TMDbKey{}},
		{MediaTypeEpisode, 500, TMDbKey{}},
		{MediaTypeBook, 500, TMDbKey{}},
	}
	for _, tt := range tests {
		if got := TMDbKeyOf(tt.mediaType, tt.id); got != tt.want {
			t.Errorf("TMDbKeyOf(%q, %d) = %v, want %v", tt.mediaType, tt.id, got, tt.want)
		}
	}
	if movieKey(500) == showKey(500) {
		t.Error("a movie and a show with the same ID have the same key")
	}
}

// ─── A movie and a show with the same TMDb ID ───────────────────────────────

// The media servers have the movie Serenity and the show Firefly, both with the TMDb
// ID 500. Only Firefly was watched, is a favorite, and has a collection and a label.

func plexWithSharedID(t *testing.T) *PlexClient {
	return NewPlexClient(serveJSON(t, map[string]string{
		"/library/sections": `{"MediaContainer":{"Directory":[{"key":"1","type":"movie"},{"key":"2","type":"show"}]}}`,
		"/library/sections/1/all": `{"MediaContainer":{"Metadata":[
			{"ratingKey":"movie-id","type":"movie","title":"Serenity","Guid":[{"id":"tmdb://500"}]}]}}`,
		"/library/sections/2/all": `{"MediaContainer":{"Metadata":[
			{"ratingKey":"show-id","type":"show","title":"Firefly","Guid":[{"id":"tmdb://500"}],
			 "Collection":[{"tag":"Browncoats"}]}]}}`,
		"/library/sections/1/label": `{"MediaContainer":{"size":0}}`,
		"/library/sections/2/label": `{"MediaContainer":{"Directory":[{"key":"11","title":"Keep"}]}}`,
		"/library/onDeck": `{"MediaContainer":{"Metadata":[
			{"ratingKey":"301","type":"episode","grandparentRatingKey":"show-id"}]}}`,
		"/status/sessions/history/all": `{"MediaContainer":{"size":1,"totalSize":1,"Metadata":[
			{"ratingKey":"301","grandparentKey":"/library/metadata/show-id","type":"episode","viewedAt":1700000000,"accountID":1}]}}`,
		"/accounts": `{"MediaContainer":{"Account":[{"id":1,"name":"mal"}]}}`,
		"/hubs/search": `{"MediaContainer":{"Hub":[{"Metadata":[
			{"ratingKey":"movie-id","type":"movie","Guid":[{"id":"tmdb://500"}]},
			{"ratingKey":"show-id","type":"show","Guid":[{"id":"tmdb://500"}]}]}]}}`,
	}), "token")
}

// jellyfinWithSharedID serves the API that Jellyfin and Emby have in common.
func jellyfinWithSharedID(t *testing.T) string {
	t.Helper()
	var (
		movie = json.RawMessage(`{"Id":"movie-id","Name":"Serenity","Type":"Movie","ProviderIds":{"Tmdb":"500"},"UserData":{"PlayCount":0}}`)
		show  = json.RawMessage(`{"Id":"show-id","Name":"Firefly","Type":"Series","ProviderIds":{"Tmdb":"500"},"Tags":["Keep"],"UserData":{"PlayCount":1,"Played":true}}`)
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		items := []json.RawMessage{movie, show}
		switch {
		case r.URL.Path == "/Users":
			writeJSON(t, w, json.RawMessage(`[{"Id":"admin","Name":"mal","Policy":{"IsAdministrator":true}}]`))
			return
		case q.Get("IncludeItemTypes") == "BoxSet":
			items = []json.RawMessage{json.RawMessage(`{"Id":"box","Name":"Browncoats"}`)}
		case q.Get("IncludeItemTypes") == "Episode":
			items = nil
		case q.Get("ParentId") == "box", q.Get("IsFavorite") == "true":
			items = []json.RawMessage{show}
		}
		writeJSON(t, w, map[string]any{"Items": items, "TotalRecordCount": len(items)})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestSharedTMDbID_MediaServers(t *testing.T) {
	type mediaServer interface {
		WatchDataProvider
		WatchlistProvider
		CollectionDataProvider
		LabelDataProvider
		NativeIDSearcher
	}
	tests := []struct {
		name   string
		client mediaServer
		ids    func(mediaServer) (map[TMDbKey]string, error)
	}{
		{"plex", plexWithSharedID(t), func(c mediaServer) (map[TMDbKey]string, error) { return c.(*PlexClient).GetTMDbToRatingKeyMap() }},
		{"jellyfin", NewJellyfinClient(jellyfinWithSharedID(t), "key"), func(c mediaServer) (map[TMDbKey]string, error) { return c.(*JellyfinClient).GetTMDbToItemIDMap() }},
		{"emby", NewEmbyClient(jellyfinWithSharedID(t), "key"), func(c mediaServer) (map[TMDbKey]string, error) { return c.(*EmbyClient).GetTMDbToItemIDMap() }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			items := []MediaItem{
				{Title: "Serenity", Type: MediaTypeMovie, TMDbID: 500},
				{Title: "Firefly", Type: MediaTypeShow, TMDbID: 500},
				{Title: "Firefly - Season 1", Type: MediaTypeSeason, TMDbID: 500},
			}
			for _, e := range []Enricher{
				NewBulkWatchEnricher(tt.name, 1, tt.client),
				NewWatchlistEnricher(tt.name, 1, tt.client),
				NewCollectionEnricher(tt.name, 1, 1, tt.client),
				NewLabelEnricher(tt.name, 1, 1, tt.client),
			} {
				if err := e.Enrich(items); err != nil {
					t.Fatalf("%s: %v", e.Name(), err)
				}
			}
			if m := items[0]; m.PlayCount != 0 || m.OnWatchlist || len(m.Collections) != 0 || len(m.Labels) != 0 {
				t.Errorf("Serenity has data of Firefly: %+v", m)
			}
			for _, s := range items[1:] {
				if s.PlayCount != 1 || !s.OnWatchlist || !reflect.DeepEqual(s.Collections, []string{"Browncoats"}) || !reflect.DeepEqual(s.Labels, []string{"Keep"}) {
					t.Errorf("%s lacks data of Firefly: %+v", s.Title, s)
				}
			}

			ids, err := tt.ids(tt.client)
			want := map[TMDbKey]string{movieKey(500): "movie-id", showKey(500): "show-id"}
			if err != nil || !reflect.DeepEqual(ids, want) {
				t.Errorf("native IDs = %v (error %v), want %v", ids, err, want)
			}
			for key, id := range want {
				if got, err := tt.client.SearchByTMDbID("Title", key); err != nil || got != id {
					t.Errorf("search for %s = %q (error %v), want %q", key, got, err, id)
				}
			}
		})
	}
}

func TestSharedTMDbID_WatchHistoryAndRequests(t *testing.T) {
	tautulli := NewTautulliClient(serveJSON(t, map[string]string{
		"/api/v2": `{"response":{"result":"success","data":{"recordsFiltered":1,"data":[
			{"rating_key":"301","grandparent_rating_key":"show-id","media_type":"episode","user":"mal","date":1700000000}]}}}`,
	}), "key")
	jellystat := NewJellystatClient(serveJSON(t, map[string]string{
		"/api/getItemsWithStats": `[{"Id":"show-id","total_play_count":1}]`,
	}), "key")
	seerr := NewSeerrClient(serveJSON(t, map[string]string{
		"/api/v1/request": `{"pageInfo":{"results":1},"results":[
			{"id":1,"status":2,"type":"tv","media":{"tmdbId":500,"mediaType":"tv"},"requestedBy":{"displayName":"mal"}}]}`,
	}), "key")
	ids := map[TMDbKey]string{movieKey(500): "movie-id", showKey(500): "show-id"}
	keys := map[string]TMDbKey{"movie-id": movieKey(500), "show-id": showKey(500)}

	played := func(i MediaItem) bool { return i.PlayCount > 0 }
	tests := []struct {
		name     string
		enricher Enricher
		matched  func(MediaItem) bool
	}{
		{"tautulli", NewTautulliEnricher(tautulli, ids), played},
		{"jellystat", NewJellystatEnricher(jellystat, keys), played},
		{"seerr", NewRequestEnricher(seerr), func(i MediaItem) bool { return i.IsRequested }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			items := []MediaItem{
				{Title: "Serenity", Type: MediaTypeMovie, TMDbID: 500},
				{Title: "Firefly", Type: MediaTypeShow, TMDbID: 500},
			}
			if err := tt.enricher.Enrich(items); err != nil {
				t.Fatal(err)
			}
			if tt.matched(items[0]) || !tt.matched(items[1]) {
				t.Errorf("Serenity matched: %v, Firefly matched: %v; want only Firefly", tt.matched(items[0]), tt.matched(items[1]))
			}
		})
	}
}
