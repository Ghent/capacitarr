package integrations

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A media server is asked for its data in many requests. If one of them fails, the rest
// must not pass as all there is, because media would look unwatched or unlabeled, and
// no rule would protect it (#200).

// page is the answer to requests whose URI contains all parts of match.
type page struct {
	match []string
	body  string
}

func (p page) matches(uri string) bool {
	for _, part := range p.match {
		if !strings.Contains(uri, part) {
			return false
		}
	}
	return true
}

// servePages serves the first page that matches. The page with the index broken is
// answered with the given status and body instead.
func servePages(t *testing.T, pages []page, broken, status int, body string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i, p := range pages {
			if !p.matches(r.URL.RequestURI()) {
				continue
			}
			if i == broken {
				http.Error(w, body, status)
				return
			}
			_ = json.NewEncoder(w).Encode(json.RawMessage(p.body))
			return
		}
		t.Errorf("unexpected request: %s", r.URL.RequestURI())
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

var plexPages = []page{
	{[]string{"/library/sections/1/all", "label=11"}, `{"MediaContainer":{"Metadata":[{"ratingKey":"1","type":"movie","title":"Serenity","Guid":[{"id":"tmdb://1001"}]}]}}`},
	{[]string{"/library/sections/1/label"}, `{"MediaContainer":{"Directory":[{"key":"11","title":"Keep"}]}}`},
	{[]string{"/library/sections/2/all", "label=11"}, `{"MediaContainer":{"size":0}}`},
	{[]string{"/library/sections/2/label"}, `{"MediaContainer":{"Directory":[{"key":"11","title":"Keep"}]}}`},
	{[]string{"/library/sections/1/all"}, `{"MediaContainer":{"Metadata":[{"ratingKey":"1","type":"movie","title":"Serenity","Guid":[{"id":"tmdb://1001"}]}]}}`},
	{[]string{"/library/sections/2/all"}, `{"MediaContainer":{"Metadata":[{"ratingKey":"2","type":"show","title":"Firefly","Guid":[{"id":"tmdb://3001"}]}]}}`},
	{[]string{"/library/sections"}, `{"MediaContainer":{"Directory":[{"key":"1","type":"movie"},{"key":"2","type":"show"}]}}`},
	{[]string{"/library/onDeck"}, `{"MediaContainer":{"Metadata":[]}}`},
	{[]string{"/status/sessions/history/all", "Start=0"}, `{"MediaContainer":{"totalSize":2,"Metadata":[{"ratingKey":"1","type":"movie","viewedAt":1,"accountID":1}]}}`},
	{[]string{"/status/sessions/history/all", "Start=1"}, `{"MediaContainer":{"totalSize":2,"Metadata":[{"ratingKey":"1","type":"movie","viewedAt":2,"accountID":1}]}}`},
	{[]string{"/accounts"}, `{"MediaContainer":{"Account":[{"id":1,"name":"mal"}]}}`},
}

// mediaBrowserPages are the pages of Jellyfin and Emby, which have the same API here.
var mediaBrowserPages = []page{
	{[]string{"/Users/u1/Items", "IsFavorite=true"}, `{"Items":[],"TotalRecordCount":0}`},
	{[]string{"/Users/u2/Items", "IsFavorite=true"}, `{"Items":[],"TotalRecordCount":0}`},
	{[]string{"/Users/u1/Items", "IncludeItemTypes=Episode"}, `{"Items":[],"TotalRecordCount":0}`},
	{[]string{"/Users/u2/Items", "IncludeItemTypes=Episode"}, `{"Items":[],"TotalRecordCount":0}`},
	{[]string{"/Users/u1/Items", "IncludeItemTypes=Movie,Series"}, `{"Items":[{"Id":"2","Type":"Series","ProviderIds":{"Tmdb":"3001"}}],"TotalRecordCount":1}`},
	{[]string{"/Users/u2/Items", "IncludeItemTypes=Movie,Series"}, `{"Items":[{"Id":"2","Type":"Series","ProviderIds":{"Tmdb":"3001"}}],"TotalRecordCount":1}`},
	{[]string{"/Users/u1/Items", "IncludeItemTypes=BoxSet"}, `{"Items":[{"Id":"b1","Name":"Space"},{"Id":"b2","Name":"Western"}]}`},
	{[]string{"/Users/u1/Items", "ParentId=b1"}, `{"Items":[]}`},
	{[]string{"/Users/u1/Items", "ParentId=b2"}, `{"Items":[]}`},
	{[]string{"/Users"}, `[{"Id":"u1","Name":"mal","Policy":{"IsAdministrator":true}},{"Id":"u2","Name":"zoe"}]`},
}

func TestMediaServers_ReportEveryFailedRequest(t *testing.T) {
	// The value lists the pages that the data is made of.
	mediaBrowser := map[string][]int{
		EnrichCapWatchData:   {2, 3, 4, 5, 9},
		EnrichCapWatchlist:   {0, 1, 9},
		EnrichCapCollections: {6, 7, 8, 9},
		EnrichCapLabels:      {4, 9},
	}
	for _, server := range []struct {
		name   string
		pages  []page
		needs  map[string][]int
		client func(url string) any
	}{
		{"plex", plexPages, map[string][]int{
			EnrichCapWatchData:   {4, 5, 6, 8, 9, 10},
			EnrichCapWatchlist:   {4, 5, 6, 7},
			EnrichCapCollections: {4, 5, 6},
			EnrichCapLabels:      {0, 1, 2, 3, 6},
		}, func(url string) any { return NewPlexClient(url, "key") }},
		{"jellyfin", mediaBrowserPages, mediaBrowser, func(url string) any { return NewJellyfinClient(url, "key") }},
		{"emby", mediaBrowserPages, mediaBrowser, func(url string) any { return NewEmbyClient(url, "key") }},
	} {
		for data, needed := range server.needs {
			t.Run(server.name+"/"+data, func(t *testing.T) {
				if err := load(server.client(servePages(t, server.pages, -1, 0, "")), data); err != nil {
					t.Fatalf("failed although every request works: %v", err)
				}
				for _, broken := range needed {
					for _, answer := range []struct {
						status int
						body   string
					}{{http.StatusInternalServerError, ""}, {http.StatusOK, `{"cut off`}} {
						url := servePages(t, server.pages, broken, answer.status, answer.body)
						if load(server.client(url), data) == nil {
							t.Errorf("no error although %v was answered with %d %s", server.pages[broken].match, answer.status, answer.body)
						}
					}
				}
			})
		}
	}
}

func load(client any, data string) error {
	var err error
	switch data {
	case EnrichCapWatchData:
		_, err = client.(WatchDataProvider).GetBulkWatchData()
	case EnrichCapWatchlist:
		_, err = client.(WatchlistProvider).GetWatchlistItems()
	case EnrichCapCollections:
		_, err = client.(CollectionDataProvider).GetCollectionMemberships()
	case EnrichCapLabels:
		_, err = client.(LabelDataProvider).GetLabelMemberships()
	default:
		panic(data)
	}
	return err
}

// Only the owner of a Plex server may read the plays and names of all users. With another
// token, Capacitarr has to do with what it gets, or it would never clean up again.
func TestPlexClient_TokenWithoutAccessToOtherUsers(t *testing.T) {
	const firstHistoryPage, laterHistoryPage, accounts = 8, 9, 10
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound} {
		for page, allowed := range map[int]bool{firstHistoryPage: true, laterHistoryPage: false, accounts: true} {
			_, err := NewPlexClient(servePages(t, plexPages, page, status, ""), "key").GetBulkWatchData()
			if (err == nil) != allowed {
				t.Errorf("%v answered with %d: error = %v, want none: %v", plexPages[page].match, status, err, allowed)
			}
		}
	}
}
