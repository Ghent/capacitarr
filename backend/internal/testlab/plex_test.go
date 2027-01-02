package testlab

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// plexSend sends a request with a token and returns the status.
func plexSend(t *testing.T, p *Plex, method, uri, contentType string, body []byte) int {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, uri, bytes.NewReader(body))
	r.Header.Set("X-Plex-Token", APIKey)
	r.Header.Set("Content-Type", contentType)
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	return w.Code
}

func newPlex() *Plex {
	return NewPlex(
		PlexLibrary{Title: "Movies", Type: "movie", Items: []PlexItem{
			{Title: "Serenity", Year: 2005, Labels: []string{"Keep", "Kids", "Sunset"}},
			{Title: "Serenity 2", Year: 2009},
		}},
		PlexLibrary{Title: "Shows", Type: "show", Items: []PlexItem{{Title: "Firefly", Year: 2002}}},
	)
}

// Every case was tried on a real Plex 1.43.6.
func TestPlex_LabelEdits(t *testing.T) {
	const item, library = "/library/metadata/1?label.locked=1&", "/library/sections/1/all?type=1&label.locked=1&"
	before := []string{"Keep", "Kids", "Sunset"}
	for _, tt := range []struct {
		name, uri string
		status    int
		want      []string
	}{
		// Editing the item replaces its labels.
		{"item: add", item + "label[0].tag.tag=New", 200, []string{"New"}},
		{"item: add several", item + "label[0].tag.tag=New&label[1].tag.tag=Keep", 200, []string{"Keep", "New"}},
		{"item: remove", item + "label[].tag.tag-=Sunset", 200, nil},
		{"item: remove, encoded", item + "label%5B%5D.tag.tag-=Sunset", 200, nil},
		{"item: remove a label that it does not have", item + "label[].tag.tag-=Other", 200, nil},
		{"item: only lock", item, 200, before},
		{"item: unknown", "/library/metadata/99?label[0].tag.tag=New", 404, before},
		// Editing the library keeps the other labels.
		{"library: add", library + "id=1&label[0].tag.tag=New", 200, []string{"Keep", "Kids", "New", "Sunset"}},
		{"library: add again", library + "id=1&label[0].tag.tag=Keep", 200, before},
		{"library: remove", library + "id=1&label[].tag.tag-=Sunset", 200, []string{"Keep", "Kids"}},
		{"library: remove in another case", library + "id=1&label[].tag.tag-=SUNSET", 200, []string{"Keep", "Kids"}},
		{"library: remove a label that it does not have", library + "id=1&label[].tag.tag-=Other", 200, before},
		{"library: remove several", library + "id=1&label[].tag.tag-=Kids,Sunset", 200, []string{"Keep"}},
		{"library: unknown item", library + "id=99&label[0].tag.tag=New", 200, before},
		{"library: item of another library", "/library/sections/2/all?type=1&id=1&label[0].tag.tag=New", 200, before},
		{"library: another type", "/library/sections/1/all?type=2&id=1&label[0].tag.tag=New", 200, before},
		{"library: no type", "/library/sections/1/all?id=1&label[0].tag.tag=New", 400, before},
		{"library: unknown", "/library/sections/99/all?type=1&id=1&label[0].tag.tag=New", 404, before},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := newPlex()
			if got := plexSend(t, p, "PUT", tt.uri, "", nil); got != tt.status {
				t.Errorf("status = %d, want %d", got, tt.status)
			}
			got := p.State("Serenity", 2005).Labels
			slices.Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Errorf("labels = %q, want %q", got, tt.want)
			}
			if got := p.State("Serenity 2", 2009).Labels; len(got) != 0 {
				t.Errorf("the other movie has the labels %q", got)
			}
		})
	}

	t.Run("library: no ID", func(t *testing.T) {
		p := newPlex()
		plexSend(t, p, "PUT", library+"label[0].tag.tag=New", "", nil)
		if !slices.Contains(p.State("Serenity", 2005).Labels, "New") || !slices.Contains(p.State("Serenity 2", 2009).Labels, "New") {
			t.Error("not every movie has the label")
		}
		if len(p.State("Firefly", 2002).Labels) != 0 {
			t.Error("a show in another library has the label too")
		}
	})
}

// Every case was tried on a real Plex 1.43.6.
func TestPlex_PosterEdits(t *testing.T) {
	const item = "/library/metadata/1"
	form := func(picture string) (string, []byte) {
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		part, err := w.CreateFormFile("file", "poster.jpg")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write([]byte(picture)) // Writing to a buffer cannot fail
		_ = w.Close()
		return w.FormDataContentType(), body.Bytes()
	}
	formType, formBody := form("new")
	emptyType, emptyBody := form("")
	const original = "The poster of Serenity"

	for _, tt := range []struct {
		name, method, uri, contentType string
		body                           []byte
		status                         int
		want                           string // Empty if there is no poster
		locked                         bool
	}{
		{"form", "POST", item + "/posters", formType, formBody, 200, "new", true},
		{"plain picture", "POST", item + "/posters", "image/jpeg", []byte("new"), 200, "new", true},
		{"empty", "POST", item + "/posters", emptyType, emptyBody, 406, original, false},
		{"unknown item", "POST", "/library/metadata/99/posters", formType, formBody, 404, original, false},
		{"default", "PUT", item + "/thumb?url=default://", "", nil, 200, original, true},
		// There is no field called poster, so this only removes the poster.
		{"clear", "PUT", item + "?thumb=&poster.locked=0", "", nil, 200, "", false},
		{"lock", "PUT", item + "?thumb.locked=1", "", nil, 200, original, true},
		{"unknown field", "PUT", item + "?poster.locked=0", "", nil, 400, original, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := newPlex()
			if got := plexSend(t, p, tt.method, tt.uri, tt.contentType, tt.body); got != tt.status {
				t.Errorf("status = %d, want %d", got, tt.status)
			}
			state := p.State("Serenity", 2005)
			if string(state.Poster) != tt.want || state.PosterLocked != tt.locked {
				t.Errorf("poster = %q, locked %v, want %q, locked %v", state.Poster, state.PosterLocked, tt.want, tt.locked)
			}
			wantStatus := http.StatusOK
			if tt.want == "" {
				wantStatus = http.StatusNotFound
			}
			if got := plexSend(t, p, "GET", item+"/thumb", "", nil); got != wantStatus {
				t.Errorf("the poster is answered with %d, want %d", got, wantStatus)
			}
		})
	}
}

// Plex splits at commas first and then decodes, as seen on a real one.
func TestPlex_RemovesLabelWithComma(t *testing.T) {
	for uri, want := range map[string]int{"Movies,%20Shows": 1, "Movies%252C%2520Shows": 0} { // Encoded once and twice
		p := NewPlex(PlexLibrary{Title: "Movies", Type: "movie", Items: []PlexItem{
			{Title: "Serenity", Year: 2005, Labels: []string{"Movies, Shows"}},
		}})
		plexSend(t, p, "PUT", "/library/sections/1/all?type=1&id=1&label[].tag.tag-="+uri, "", nil)
		if got := p.State("Serenity", 2005).Labels; len(got) != want {
			t.Errorf("%s: labels = %q, want %d", uri, got, want)
		}
	}
}

// Plex leaves out the other collections of an item without saying so.
func TestPlex_ListsAtMostTwoCollections(t *testing.T) {
	p := NewPlex(PlexLibrary{Title: "Movies", Type: "movie", Items: []PlexItem{
		{Title: "Serenity", Year: 2005, Collections: []string{"Serenity Collection", "Movie Night", "Space"}},
	}})
	var answer struct {
		MediaContainer struct {
			Metadata []struct{ Collection []struct{ Tag string } }
		}
	}
	send(t, p, "GET", "/library/sections/1/all?X-Plex-Token="+APIKey, "", &answer)
	if items := answer.MediaContainer.Metadata; len(items) != 1 || len(items[0].Collection) != 2 {
		t.Errorf("items = %+v, want one with two collections", items)
	}
}

func TestPlex_NeedsAToken(t *testing.T) {
	for uri, want := range map[string]int{"/identity": 200, "/library/sections": 401, "/library/sections?X-Plex-Token=" + APIKey: 200} {
		if got := send(t, newPlex(), "GET", uri, "", nil); got != want {
			t.Errorf("GET %s = %d, want %d", uri, got, want)
		}
	}
}

// The sample items of Plex must be those of Radarr and Sonarr, or nothing links them.
func TestSampleLibrariesMatchTheApps(t *testing.T) {
	type media struct {
		Title  string
		Year   int
		TmdbID int
	}
	lab := withPlex()
	want, got := make([]media, 0, 6), make([]media, 0, 6)
	for _, uri := range []string{"/radarr/api/v3/movie", "/sonarr/api/v3/series"} {
		var items []media
		send(t, lab, "GET", uri, "", &items)
		want = append(want, items...)
	}
	for _, library := range sampleLibraries() {
		for _, item := range library.Items {
			got = append(got, media{item.Title, item.Year, item.TmdbID})
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("Plex has %v, want %v", got, want)
	}
}
