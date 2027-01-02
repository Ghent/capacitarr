package integrations

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"capacitarr/internal/testlab"
	"capacitarr/internal/testlab/labtest"
)

// answers starts a server that has these answers by path and query, without the token that
// Plex gets there. Anything else fails.
func answers(t *testing.T, byRequest map[string]string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := r.URL.RequestURI()
		for _, token := range []string{"?X-Plex-Token=key", "&X-Plex-Token=key"} {
			request = strings.TrimSuffix(request, token)
		}
		answer, ok := byRequest[request]
		if !ok {
			http.Error(w, "unexpected request", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(json.RawMessage(answer)); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func movieItem(id string, tmdbID int) CollectionItem {
	return CollectionItem{ID: id, TMDb: NewTMDbKey(MediaTypeMovie, tmdbID)}
}

func TestPlexClient_GetCollections(t *testing.T) {
	item := func(title string, tmdbID int, collections ...string) testlab.PlexItem {
		return testlab.PlexItem{Title: title, Year: 2005, TmdbID: tmdbID, Collections: collections}
	}
	plex := testlab.NewPlex(
		testlab.PlexLibrary{Title: "Movies", Type: "movie", SmartCollections: []string{"Recently Added"}, Items: []testlab.PlexItem{
			item("Serenity", 16320, "A", "B", "C"), // The list of movies only names two of them
			item("Serenity 2", 16321, "C"),
		}},
		testlab.PlexLibrary{Title: "Movies in 4K", Type: "movie", Items: []testlab.PlexItem{item("Serenity", 16320, "A")}},
		testlab.PlexLibrary{Title: "Shows", Type: "show", Items: []testlab.PlexItem{item("Firefly", 1437, "A")}},
	)
	plex.RenameCollection("C", "Renamed")
	entry := testlab.Entry{Name: "plex", Service: plex}
	url := labtest.Start(t, testlab.New(entry)) + entry.Path()

	got, err := NewPlexClient(url, testlab.APIKey).GetCollections()
	if err != nil {
		t.Fatal(err)
	}
	// The items have the keys 1 to 4.
	want := []Collection{
		{ID: "5", Name: "A", Items: []CollectionItem{movieItem("1", 16320)}},
		{ID: "6", Name: "B", Items: []CollectionItem{movieItem("1", 16320)}},
		{ID: "7", Name: "Renamed", Items: []CollectionItem{movieItem("1", 16320), movieItem("2", 16321)}},
		{ID: "8", Name: "A", Items: []CollectionItem{movieItem("3", 16320)}},
		{ID: "9", Name: "A", Items: []CollectionItem{{ID: "4", TMDb: NewTMDbKey(MediaTypeShow, 1437)}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("collections = %+v\nwant %+v", got, want)
	}
}

func TestPlexClient_GetCollections_Incomplete(t *testing.T) {
	const (
		libraries = `{"MediaContainer":{"Directory":[{"key":"1","title":"Movies","type":"movie"}]}}`
		list      = `{"MediaContainer":{"Metadata":[{"ratingKey":"7","title":"A","childCount":2}]}}`
		children  = "/library/collections/7/children?includeGuids=1"
	)
	for name, tt := range map[string]struct {
		byRequest map[string]string
		want      string
	}{
		"libraries fail": {nil, "500"},
		"list fails":     {map[string]string{"/library/sections": libraries}, `collections of library "Movies"`},
		"items fail":     {map[string]string{"/library/sections": libraries, "/library/sections/1/collections": list}, `fetch collection "A"`},
		"an item is missing": {map[string]string{
			"/library/sections": libraries, "/library/sections/1/collections": list,
			children: `{"MediaContainer":{"Metadata":[{"ratingKey":"1","type":"movie"}]}}`,
		}, "has 2 items, but Plex only sent 1"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := NewPlexClient(answers(t, tt.byRequest), "key").GetCollections()
			if err == nil || !strings.Contains(err.Error(), tt.want) || got != nil {
				t.Errorf("collections = %+v, error %v, want only an error with %q", got, err, tt.want)
			}
		})
	}
}

func TestRadarrClient_GetCollections(t *testing.T) {
	url := answers(t, map[string]string{"/api/v3/movie": `[
		{"id":1,"hasFile":true,"tmdbId":16320,"collection":{"title":"Serenity Collection","tmdbId":900}},
		{"id":2,"hasFile":true,"tmdbId":16321},
		{"id":3,"hasFile":false,"tmdbId":16322,"collection":{"title":"Serenity Collection","tmdbId":900}},
		{"id":4,"hasFile":true,"tmdbId":16323,"collection":{"title":"Serenity Collection","tmdbId":901}},
		{"id":5,"hasFile":true,"tmdbId":16324,"collection":{"title":"Serenity Collection","tmdbId":900}}
	]`})
	got, err := NewRadarrClient(url, "key").GetCollections()
	if err != nil {
		t.Fatal(err)
	}
	// Without a TMDb key, because the movies of another Radarr are not in this collection.
	want := []Collection{
		{ID: "900", Name: "Serenity Collection", Items: []CollectionItem{{ID: "1"}, {ID: "5"}}},
		{ID: "901", Name: "Serenity Collection", Items: []CollectionItem{{ID: "4"}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("collections = %+v\nwant %+v", got, want)
	}

	if got, err := NewRadarrClient(answers(t, nil), "key").GetCollections(); err == nil || got != nil {
		t.Errorf("collections = %+v, error %v, want only an error", got, err)
	}
}

// boxSetServers are the clients that read box sets.
var boxSetServers = map[string]func(url string) CollectionProvider{
	"jellyfin": func(url string) CollectionProvider { return NewJellyfinClient(url, "key") },
	"emby":     func(url string) CollectionProvider { return NewEmbyClient(url, "key") },
}

const (
	boxSetUsers = `[{"Id":"u1","Name":"Mal"},{"Id":"u2","Name":"Zoe","Policy":{"IsAdministrator":true}}]`
	boxSetList  = "/Users/u2/Items?IncludeItemTypes=BoxSet&Recursive=true&Fields=ProviderIds"
	boxSetItems = "/Users/u2/Items?ParentId=s1&Fields=ProviderIds"
)

func TestBoxSets(t *testing.T) {
	for name, client := range boxSetServers {
		t.Run(name, func(t *testing.T) {
			provider := client(answers(t, map[string]string{
				"/Users":   boxSetUsers,
				boxSetList: `{"Items":[{"Id":"s1","Name":"Space Westerns"}],"TotalRecordCount":1}`,
				boxSetItems: `{"Items":[
					{"Id":"m1","Type":"Movie","ProviderIds":{"Tmdb":"16320"}},
					{"Id":"f1","Type":"Series","ProviderIds":{"Tmdb":"1437"}},
					{"Id":"m2","Type":"Movie"}
				],"TotalRecordCount":3}`,
			}))
			got, err := provider.GetCollections()
			if err != nil {
				t.Fatal(err)
			}
			firefly := NewTMDbKey(MediaTypeShow, 1437)
			want := []Collection{{ID: "s1", Name: "Space Westerns", Items: []CollectionItem{
				movieItem("m1", 16320), {ID: "f1", TMDb: firefly}, {ID: "m2"}, // Without a TMDb ID
			}}}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("collections = %+v\nwant %+v", got, want)
			}

			names, err := provider.(CollectionDataProvider).GetCollectionMemberships()
			wantNames := map[TMDbKey][]string{NewTMDbKey(MediaTypeMovie, 16320): {"Space Westerns"}, firefly: {"Space Westerns"}}
			if err != nil || !reflect.DeepEqual(names, wantNames) {
				t.Errorf("names = %v, error %v, want %v", names, err, wantNames)
			}
		})
	}
}

func TestBoxSets_Incomplete(t *testing.T) {
	const sets = `{"Items":[{"Id":"s1","Name":"Space Westerns"}],"TotalRecordCount":1}`
	for name, client := range boxSetServers {
		for problem, tt := range map[string]struct {
			byRequest map[string]string
			want      string
		}{
			"users fail":       {nil, "administrator"},
			"list fails":       {map[string]string{"/Users": boxSetUsers}, "fetch box sets"},
			"a set is missing": {map[string]string{"/Users": boxSetUsers, boxSetList: `{"Items":[],"TotalRecordCount":1}`}, "has 1, but only sent 0"},
			"items fail":       {map[string]string{"/Users": boxSetUsers, boxSetList: sets}, `fetch box set "Space Westerns"`},
			"an item is missing": {map[string]string{
				"/Users": boxSetUsers, boxSetList: sets, boxSetItems: `{"Items":[{"Id":"m1","Type":"Movie"}],"TotalRecordCount":2}`,
			}, "has 2, but only sent 1"},
		} {
			t.Run(name+"/"+problem, func(t *testing.T) {
				got, err := client(answers(t, tt.byRequest)).GetCollections()
				if err == nil || !strings.Contains(err.Error(), tt.want) || got != nil {
					t.Errorf("collections = %+v, error %v, want only an error with %q", got, err, tt.want)
				}
			})
		}
	}
}

// collectionStub is a server with these collections, or with an error.
type collectionStub struct {
	collections []Collection
	err         error
}

func (s collectionStub) GetCollections() ([]Collection, error) { return s.collections, s.err }

func TestRegistry_LoadCollections(t *testing.T) {
	registry := NewIntegrationRegistry()
	registry.Register(7, collectionStub{collections: []Collection{{ID: "1", Name: "A"}}})
	registry.Register(5, collectionStub{err: errors.New("no answer")})
	registry.Register(2, collectionStub{collections: []Collection{{ID: "1", Name: "A"}, {ID: "2", Name: "B"}}})

	collections, missing := registry.LoadCollections()
	want := []Collection{{IntegrationID: 2, ID: "1", Name: "A"}, {IntegrationID: 2, ID: "2", Name: "B"}, {IntegrationID: 7, ID: "1", Name: "A"}}
	if !reflect.DeepEqual(collections, want) {
		t.Errorf("collections = %+v\nwant %+v", collections, want)
	}
	if wantMissing := []MissingData{{IntegrationID: 5, Kind: EnrichCapCollections}}; !reflect.DeepEqual(missing, wantMissing) {
		t.Errorf("missing = %+v, want %+v", missing, wantMissing)
	}

	registry.Unregister(2)
	if collections, _ := registry.LoadCollections(); !reflect.DeepEqual(collections, want[2:]) {
		t.Errorf("collections without a removed server = %+v, want %+v", collections, want[2:])
	}
	registry.Clear()
	if collections, missing := registry.LoadCollections(); collections != nil || missing != nil {
		t.Errorf("an empty registry has %v and misses %v", collections, missing)
	}
}
