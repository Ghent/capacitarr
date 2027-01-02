package integrations

import (
	"testing"

	"capacitarr/internal/testlab/apishape"
)

// TestClientsReadWhatAppsSend checks that the real apps send every field that our
// clients read, in the same place and with a type that fits. encoding/json ignores a
// field that is missing, so a wrong name would otherwise only show as missing data.
func TestClientsReadWhatAppsSend(t *testing.T) {
	const history = "/status/sessions/history/all?X-Plex-Container-Start=0&X-Plex-Container-Size=1000&sort=viewedAt:desc"

	for _, tt := range []struct {
		app     string
		answers []string // All the answers that the client reads into the type
		into    any
		known   map[string]string // Differences by path, with a reason
	}{
		{app: "radarr", answers: []string{"/api/v3/movie"}, into: []radarrMovie{}, known: map[string]string{
			"[].collection.name": "#216: Radarr calls it title, so its collections are never recognized",
		}},
		// The fields of arrFile that Radarr has. The others are for the other apps.
		{app: "radarr", answers: []string{"/api/v3/moviefile?movieId={id}"}, into: []struct {
			ID      int `json:"id"`
			MovieID int `json:"movieId"`
		}{}},
		{app: "sonarr", answers: []string{"/api/v3/series"}, into: []sonarrSeries{}},
		{app: "sonarr", answers: []string{"/api/v3/episodefile?seriesId={id}"}, into: []sonarrEpisodeFile{}},

		{app: "plex", answers: []string{"/library/sections"}, into: plexLibraryResponse{}},
		{app: "plex", answers: []string{
			"/library/sections/{movies}/all?includeGuids=1",
			"/library/sections/{shows}/all?includeGuids=1",
			"/library/collections/{movies}/children?includeGuids=1",
			"/library/collections/{shows}/children?includeGuids=1",
			"/library/onDeck?includeGuids=1",
		}, into: plexMediaResponse{}},
		{app: "plex", answers: []string{"/hubs/search?query=the&includeGuids=1&limit=25"}, into: plexSearchResponse{}, known: map[string]string{
			"MediaContainer.Hub[].Metadata[].Rating": "Not read. Only some answers have it, and it must not be mistaken for rating",
		}},
		{app: "plex", answers: []string{"/library/sections/{movies}/collections", "/library/sections/{shows}/collections"}, into: plexCollectionResponse{}},
		{app: "plex", answers: []string{"/library/sections/{movies}/label"}, into: plexLabelResponse{}},
		{app: "plex", answers: []string{"/library/sections/{shows}/label"}, into: plexLabelResponse{}},
		{app: "plex", answers: []string{"/library/metadata/{movie}", "/library/metadata/{show}"}, into: plexItemResponse{}},
		{app: "plex", answers: []string{"/accounts"}, into: plexAccountsResponse{}},
		{app: "plex", answers: []string{history}, into: plexHistoryResponse{}},
	} {
		compareClient(t, tt.app, tt.answers, tt.into, tt.known)
	}

	for _, app := range []string{"radarr", "sonarr"} {
		for path, into := range map[string]any{
			"/api/v3/diskspace":              []arrDiskSpace{},
			"/api/v3/rootfolder":             []arrRootFolder{},
			"/api/v3/qualityprofile":         []arrQualityProfile{},
			"/api/v3/language":               []arrLanguage{},
			"/api/v3/tag":                    []arrTag{},
			"/api/v3/config/mediamanagement": arrMediaManagement{},
		} {
			compareClient(t, app, []string{path}, into, nil)
		}
	}
}

func compareClient(t *testing.T, app string, answers []string, into any, known map[string]string) {
	t.Helper()
	recording, err := apishape.Load(app)
	if err != nil {
		t.Fatal(err)
	}
	sent, err := recording.Answer(answers...)
	if err != nil {
		t.Fatal(err)
	}
	for _, difference := range apishape.Unexpected(sent.ClientDifferences(into), known) {
		t.Errorf("%s %v into %T: %s", app, answers, into, difference)
	}
}
