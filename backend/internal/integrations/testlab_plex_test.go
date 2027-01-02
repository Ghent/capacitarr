package integrations

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"capacitarr/internal/testlab"
	"capacitarr/internal/testlab/labtest"
)

// startPlex returns a client for the Plex of the predefined lab, and a function that
// returns another one, because a client asks for the library only once.
func startPlex(t *testing.T) (*testlab.Plex, func() *PlexClient) {
	t.Helper()
	scenario, err := testlab.FindScenario("plex")
	if err != nil {
		t.Fatal(err)
	}
	lab := scenario.Build()
	url := labtest.Start(t, lab)
	for _, entry := range lab.Entries() {
		if plex, ok := entry.Service.(*testlab.Plex); ok {
			return plex, func() *PlexClient { return NewPlexClient(url+entry.Path(), testlab.APIKey) }
		}
	}
	t.Fatal("the lab has no Plex")
	return nil, nil
}

var (
	labSerenity = NewTMDbKey(MediaTypeMovie, 1001)
	labRising   = NewTMDbKey(MediaTypeMovie, 1004)
	labFirefly  = NewTMDbKey(MediaTypeShow, 3001)
)

func TestLab_PlexConnection(t *testing.T) {
	_, client := startPlex(t)
	if err := client().TestConnection(); err != nil {
		t.Errorf("TestConnection: %v", err)
	}
	wrong := client()
	wrong.Token = "wrong"
	if err := wrong.TestConnection(); err == nil {
		t.Error("a wrong token was accepted")
	}
}

func TestLab_PlexCollections(t *testing.T) {
	_, client := startPlex(t)
	got, err := client().GetCollectionMemberships()
	if err != nil {
		t.Fatal(err)
	}
	want := map[TMDbKey][]string{
		labSerenity:                      {"Serenity Collection", "Movie Night"},
		NewTMDbKey(MediaTypeMovie, 1002): {"Serenity Collection"},
		NewTMDbKey(MediaTypeMovie, 1003): {"Movie Night"},
	}
	if !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("collections = %v, want %v", got, want)
	}
}

func TestLab_PlexLabels(t *testing.T) {
	plex, client := startPlex(t)
	wantLabels := func(want map[TMDbKey][]string) {
		t.Helper()
		got, err := client().GetLabelMemberships()
		if err != nil {
			t.Fatal(err)
		}
		if !maps.EqualFunc(got, want, slices.Equal) {
			t.Errorf("labels = %v, want %v", got, want)
		}
	}
	keep := map[TMDbKey][]string{NewTMDbKey(MediaTypeMovie, 1003): {"Keep"}}
	wantLabels(keep)

	// The comma and the percent sign have a meaning for Plex.
	const label = "Leaving, 50% & soon"
	for _, movie := range []struct {
		year   int
		tmdbID int
		own    []string // Labels of the user, which must stay (#269)
	}{{2005, 1001, nil}, {2019, 1003, []string{"Keep"}}} {
		key := plex.State("Serenity", movie.year).RatingKey
		for range 2 { // Twice is the same as once
			if err := client().AddLabel(key, label); err != nil {
				t.Fatal(err)
			}
		}
		with := maps.Clone(keep)
		with[NewTMDbKey(MediaTypeMovie, movie.tmdbID)] = append(slices.Clone(movie.own), label)
		wantLabels(with)

		for range 2 {
			if err := client().RemoveLabel(key, label); err != nil {
				t.Fatal(err)
			}
		}
		wantLabels(keep)
	}

	show := plex.State("Firefly", 2002).RatingKey
	if err := client().AddLabel(show, label); err != nil {
		t.Fatal(err)
	}
	if got := plex.State("Firefly", 2002).Labels; !slices.Equal(got, []string{label}) {
		t.Errorf("labels of the show = %q, want %q", got, label)
	}
}

// Without the ID or library of the item, Plex would change others too.
func TestPlexClient_LabelsOnlyOneItem(t *testing.T) {
	for name, tt := range map[string]struct{ itemID, answer string }{
		"no ID":      {"", `{"MediaContainer":{"Metadata":[{"type":"movie","librarySectionID":1}]}}`},
		"no library": {"1", `{"MediaContainer":{"Metadata":[{"type":"movie"}]}}`},
		"no item":    {"1", `{"MediaContainer":{}}`},
		"two items":  {"1,2", `{"MediaContainer":{"Metadata":[{"type":"movie","librarySectionID":1},{"type":"movie","librarySectionID":1}]}}`},
		"an episode": {"1", `{"MediaContainer":{"Metadata":[{"type":"episode","librarySectionID":1}]}}`},
	} {
		t.Run(name, func(t *testing.T) {
			changes := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					changes++
				}
				_ = json.NewEncoder(w).Encode(json.RawMessage(tt.answer)) // The client notices if this fails
			}))
			defer server.Close()
			client := NewPlexClient(server.URL, "token")
			if err := client.AddLabel(tt.itemID, "New"); err == nil {
				t.Error("AddLabel reported no error")
			}
			if err := client.RemoveLabel(tt.itemID, "New"); err == nil {
				t.Error("RemoveLabel reported no error")
			}
			if changes != 0 {
				t.Errorf("sent %d changes, want none", changes)
			}
		})
	}
}

func TestLab_PlexPosters(t *testing.T) {
	plex, client := startPlex(t)
	key := plex.State("Serenity", 2005).RatingKey
	if err := client().UploadPosterImage(key, []byte("overlay"), "image/jpeg"); err != nil {
		t.Fatal(err)
	}
	got, _, err := client().GetPosterImage(key)
	if err != nil || string(got) != "overlay" {
		t.Errorf("poster = %q (error %v), want the uploaded one", got, err)
	}
	if !plex.State("Serenity", 2005).PosterLocked {
		t.Error("the poster is not locked, so Plex may replace it")
	}

	if err := client().RestorePosterImage(key); err != nil {
		t.Fatal(err)
	}
	if got := plex.State("Serenity", 2005); string(got.Poster) != "The poster of Serenity" || got.PosterLocked {
		t.Errorf("poster = %q, locked %v, want the first one, unlocked", got.Poster, got.PosterLocked)
	}
}

// The plays of all users count, and those of episodes count for their show.
func TestLab_PlexPlays(t *testing.T) {
	_, client := startPlex(t)
	got, err := client().GetBulkWatchData()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 6 {
		t.Errorf("watch data for %d items, want all 6", len(got))
	}
	for key, want := range map[TMDbKey]struct {
		plays int
		users []string
	}{
		labSerenity: {0, nil},
		labRising:   {2, []string{"Mal", "Zoe"}},
		labFirefly:  {2, []string{"Mal"}},
	} {
		data := got[key]
		if data == nil || data.PlayCount != want.plays || !slices.Equal(data.Users, want.users) {
			t.Errorf("watch data of %s = %+v, want %+v", key, data, want)
		}
	}
}

func TestLab_PlexSearch(t *testing.T) {
	plex, client := startPlex(t)
	got, err := client().SearchByTMDbID("Serenity", NewTMDbKey(MediaTypeMovie, 1003))
	if want := plex.State("Serenity", 2019).RatingKey; err != nil || got != want {
		t.Errorf("found %q (error %v), want %q", got, err, want)
	}
	if got, err := client().SearchByTMDbID("Firefly", labSerenity); err == nil {
		t.Errorf("found %q for the ID of another item", got)
	}
}

// Callers look up an item again if Plex no longer knows its key.
func TestLab_PlexReportsUnknownItems(t *testing.T) {
	_, client := startPlex(t)
	for name, err := range map[string]error{
		"AddLabel":           client().AddLabel("999", "New"),
		"RemoveLabel":        client().RemoveLabel("999", "New"),
		"UploadPosterImage":  client().UploadPosterImage("999", []byte("overlay"), "image/jpeg"),
		"RestorePosterImage": client().RestorePosterImage("999"),
	} {
		if !IsNotFoundError(err) {
			t.Errorf("%s: error = %v, want not found", name, err)
		}
	}
}
