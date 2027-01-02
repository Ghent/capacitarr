package apishape

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func shapeOf(t *testing.T, answers ...string) Shape {
	t.Helper()
	shape := Shape{}
	for _, answer := range answers {
		if err := shape.add([]byte(answer)); err != nil {
			t.Fatalf("add %s: %v", answer, err)
		}
	}
	return shape
}

func TestShape_KeepsTypesAndNoValues(t *testing.T) {
	got := shapeOf(t,
		`[{"id":1,"title":"Serenity","rating":7,"file":null,"tags":[]}]`,
		`[{"id":2,"title":"Serenity 2","rating":7.5,"file":{"size":5}}]`,
	)
	want := Shape{
		".": "array", "[]": "object", "[].id": "integer", "[].title": "string", "[].rating": "number",
		"[].file": "null|object", "[].file.size": "integer", "[].tags": "array",
	}
	if !maps.Equal(got, want) {
		t.Errorf("shape = %v, want %v", got, want)
	}
}

func TestShape_RefusesDataInFieldNames(t *testing.T) {
	for _, name := range []string{"Serenity (2005)", "/movies", "192.168.1.5", "user@example.com", ""} {
		err := Shape{}.add(fmt.Appendf(nil, `{"plays":{%q:3}}`, name))
		if err == nil {
			t.Errorf("accepted the field name %q", name)
		} else if name != "" && strings.Contains(err.Error(), name) {
			t.Errorf("the error repeats the field name %q: %v", name, err)
		}
	}
}

func TestFakeDifferences(t *testing.T) {
	app := shapeOf(t, `[{"id":1,"rating":7.5,"added":"2020","collection":{"title":"Serenity"}}]`)
	for answer, want := range map[string][]string{
		`[{"id":1}]`:                           nil, // A fake need not send everything
		`[{"rating":7}]`:                       nil, // A number without a fraction is still a number
		`[]`:                                   nil,
		`[{"id":1.5}]`:                         {"[].id"},
		`[{"added":null}]`:                     {"[].added"},
		`[{"name":"Serenity"}]`:                {"[].name"},
		`[{"collection":{"name":"Serenity"}}]`: {"[].collection.name"},
		`[{"title":"Serenity"}]`:               {"[].title"}, // In another place
		`[{"statistics":{"size":5,"files":[1]}}]`: {"[].statistics"},
		`{"id":1}`: {".", "id"},
	} {
		if got := slices.Sorted(maps.Keys(app.FakeDifferences(shapeOf(t, answer)))); !slices.Equal(got, want) {
			t.Errorf("differences of %s = %v, want %v", answer, got, want)
		}
	}
}

func TestClientDifferences(t *testing.T) {
	app := shapeOf(t, `[{"id":1,"size":5,"rating":7.5,"file":{"added":"2020"}}]`, `[{"id":2,"file":null}]`)
	type file struct {
		Added string `json:"added"`
	}
	for _, tt := range []struct {
		name string
		into any
		want []string
	}{
		{"fits", []struct {
			ID   int     `json:"id"`
			Size float64 `json:"size"` // Can hold a whole number
			File *file   `json:"file,omitempty"`
		}{}, nil},
		{"wrong name", []struct {
			File struct {
				Date string `json:"date"`
			} `json:"file"`
		}{}, []string{"[].file.date"}},
		{"wrong case", []struct {
			ID int `json:"Id"`
		}{}, []string{"[].Id"}},
		{"wrong type", []struct {
			ID     string `json:"id"`
			Rating int    `json:"rating"` // Cannot hold 7.5
		}{}, []string{"[].id", "[].rating"}},
		{"only names the missing object", []struct {
			Collection file `json:"collection"`
		}{}, []string{"[].collection"}},
	} {
		if got := slices.Sorted(maps.Keys(app.ClientDifferences(tt.into))); !slices.Equal(got, tt.want) {
			t.Errorf("%s: differences = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestUnexpected(t *testing.T) {
	found := map[string]string{"known": "x", "new": "x"}
	got := Unexpected(found, map[string]string{"known": "a reason", "fixed": "a reason"})
	if len(got) != 2 || !strings.HasPrefix(got[0], "fixed: no longer differs") || got[1] != "new: x" {
		t.Errorf("unexpected = %q", got)
	}
}

type movie struct {
	ID int `json:"id"`
}

// fakeRadarr answers every request of a recording, and writes down what it was asked.
// Only the third movie has a file.
func fakeRadarr(movies []movie, requests *[]string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*requests = append(*requests, r.Method+" "+r.URL.RequestURI())
		switch {
		case r.Header.Get("X-Api-Key") != "secret":
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/api/v3/system/status":
			_, _ = w.Write([]byte(`{"version":"7.1.2"}`))
		case r.URL.Path == "/api/v3/movie":
			_ = json.NewEncoder(w).Encode(movies)
		case strings.HasPrefix(r.URL.Path, "/api/v3/movie/"):
			_, _ = w.Write([]byte(`{"id":1}`))
		case r.URL.Query().Get("movieId") == "3":
			_, _ = w.Write([]byte(`[{"size":5}]`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	})
}

func TestRecord(t *testing.T) {
	var requests []string
	server := httptest.NewServer(fakeRadarr([]movie{{1}, {2}, {3}}, &requests))
	defer server.Close()

	got, err := Record(t.Context(), "radarr", server.URL+"/", "secret")
	if err != nil {
		t.Fatalf("Record: %v", err)
	}
	if got.App != "radarr" || got.Version != "7.1.2" {
		t.Errorf("recorded %s %s, want radarr 7.1.2", got.App, got.Version)
	}
	if files := got.Answers["/api/v3/moviefile?movieId={id}"]; files["[].size"] != "integer" {
		t.Errorf("files = %v, want the fields of the only file", files)
	}
	for _, request := range requests {
		if !strings.HasPrefix(request, "GET ") {
			t.Errorf("sent %s, want only GET requests", request)
		}
	}
}

func TestRecord_Fails(t *testing.T) {
	var requests, elsewhere []string
	radarr := httptest.NewServer(fakeRadarr([]movie{}, &requests))
	defer radarr.Close()
	other := httptest.NewServer(fakeRadarr([]movie{}, &elsewhere))
	defer other.Close()
	redirect := httptest.NewServer(http.RedirectHandler(other.URL+"/api/v3/system/status", http.StatusFound))
	defer redirect.Close()

	for _, tt := range []struct{ name, app, url, key, want string }{
		{"unknown app", "lidarr", radarr.URL, "secret", "only plex, radarr, sonarr"},
		{"wrong key", "radarr", radarr.URL, "wrong", "status 401"},
		{"nothing to record", "radarr", radarr.URL, "secret", "the library has nothing to record for /api/v3/movie/{id}"},
		{"redirect", "radarr", redirect.URL, "secret", "status 302"},
	} {
		if _, err := Record(t.Context(), tt.app, tt.url, tt.key); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: error = %v, want %q", tt.name, err, tt.want)
		}
	}
	if len(elsewhere) != 0 {
		t.Errorf("followed a redirect with the key: %v", elsewhere)
	}
}

// TestRecordings checks the saved files, because they are public: only names of fields
// and types, and every request that is compared.
func TestRecordings(t *testing.T) {
	types := []string{typeObject, typeArray, typeString, typeBool, typeNumber, typeInteger, typeNull}
	for name, app := range apps {
		r, err := Load(name)
		if err != nil {
			t.Fatalf("Load %s: %v", name, err)
		}
		if r.App != name || r.Version == "" || len(r.Answers) != len(app.requests) {
			t.Errorf("the recording of %s is from %q %q and has %d of %d answers", name, r.App, r.Version, len(r.Answers), len(app.requests))
		}
		for _, request := range app.requests {
			if len(r.Answers[request.path]) == 0 {
				t.Errorf("the recording of %s has no answer to %s", name, request.path)
			}
		}
		for request, shape := range r.Answers {
			for path := range shape {
				for field := range strings.SplitSeq(strings.ReplaceAll(path, "[]", ""), ".") {
					if field != "" && !fieldName.MatchString(field) {
						t.Errorf("%s %s: %q is not a field name", name, request, field)
					}
				}
				for _, kind := range shape.types(path) {
					if !slices.Contains(types, kind) {
						t.Errorf("%s %s: %s has the type %q", name, request, path, kind)
					}
				}
			}
		}
	}
}
