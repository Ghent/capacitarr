package testlab

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// send makes an authenticated request and decodes the response into out, if given.
func send(t *testing.T, h http.Handler, method, uri, body string, out any) int {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, uri, strings.NewReader(body))
	r.Header.Set("X-Api-Key", APIKey)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s returned invalid JSON: %v", method, uri, err)
		}
	}
	return w.Code
}

func oneDisk(d *Disk) Storage { return Storage{Mounts: []Mount{{Path: "/media", Disk: d}}} }

func wantFree(t *testing.T, d *Disk, want int64) {
	t.Helper()
	if _, free := d.Space(); free != want {
		t.Errorf("free space = %d GB, want %d GB", free/GB, want/GB)
	}
}

func TestDiskAt_UsesMostSpecificMount(t *testing.T) {
	root, media, tv := NewDisk(GB, 0), NewDisk(GB, 0), NewDisk(GB, 0)
	mounts := []Mount{{"/", root}, {"/media", media}, {"/media/tv", tv}}
	for path, want := range map[string]*Disk{
		"/media/tv/Firefly":  tv,
		"/media/tv2/Firefly": media,
		"/media":             media,
		"/other":             root,
	} {
		if diskAt(mounts, path) != want {
			t.Errorf("diskAt(%q) returned the wrong disk", path)
		}
	}
}

// Statuses are from the upstream controllers and error handlers.
func TestStatuses(t *testing.T) {
	newRadarr := func() Service { return NewRadarr(oneDisk(NewDisk(100*GB, 0)), Movie{Title: "Serenity", Size: GB}) }
	newSonarr := func() Service {
		return NewSonarr(oneDisk(NewDisk(100*GB, 0)), Show{Title: "Firefly", Seasons: []Season{{1, 2, GB}}})
	}
	for _, tt := range []struct {
		name              string
		service           Service
		method, uri, body string
		want              int
	}{
		{"unknown movie", newRadarr(), "DELETE", "/api/v3/movie/99", "", 404},
		{"invalid boolean", newRadarr(), "DELETE", "/api/v3/movie/1?deleteFiles=maybe", "", 400},
		{"unknown series", newSonarr(), "DELETE", "/api/v3/series/99", "", 500},
		{"files without a series", newSonarr(), "GET", "/api/v3/episodefile", "", 400},
		{"files of an unknown series", newSonarr(), "GET", "/api/v3/episodefile?seriesId=99", "", 404},
		{"bulk delete of nothing", newSonarr(), "DELETE", "/api/v3/episodefile/bulk", `{"episodeFileIds":[]}`, 400},
		{"bulk delete with an unknown file", newSonarr(), "DELETE", "/api/v3/episodefile/bulk", `{"episodeFileIds":[1,99]}`, 500},
		{"unsupported endpoint", newSonarr(), "GET", "/api/v3/calendar", "", 501},
		{"unsupported method", newRadarr(), "PUT", "/api/v3/movie", "", 501},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := send(t, tt.service, tt.method, tt.uri, tt.body, nil); got != tt.want {
				t.Errorf("status = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestArr_RequiresAPIKey(t *testing.T) {
	radarr := NewRadarr(oneDisk(NewDisk(GB, 0)))
	for _, key := range []string{"", "wrong"} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/api/v3/movie", nil)
		r.Header.Set("X-Api-Key", key)
		w := httptest.NewRecorder()
		radarr.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("status with key %q = %d, want 401", key, w.Code)
		}
	}
}

func TestRadarr_DeleteKeepsFilesUnlessAsked(t *testing.T) {
	disk := NewDisk(100*GB, 0)
	radarr := NewRadarr(oneDisk(disk),
		Movie{Title: "Serenity", Size: 10 * GB}, Movie{Title: "Serenity 2", Size: 20 * GB})

	send(t, radarr, "DELETE", "/api/v3/movie/1", "", nil)
	wantFree(t, disk, 70*GB)
	send(t, radarr, "DELETE", "/api/v3/movie/2?deleteFiles=true", "", nil)
	wantFree(t, disk, 90*GB)

	var left []radarrMovie
	send(t, radarr, "GET", "/api/v3/movie", "", &left)
	if len(left) != 0 {
		t.Errorf("movies left = %v, want none", left)
	}
}

func TestSonarr_BulkDeleteIsAllOrNothing(t *testing.T) {
	disk := NewDisk(100*GB, 0)
	sonarr := NewSonarr(oneDisk(disk), Show{Title: "Firefly", Seasons: []Season{{1, 3, 10 * GB}}})

	send(t, sonarr, "DELETE", "/api/v3/episodefile/bulk", `{"episodeFileIds":[1,99]}`, nil)
	wantFree(t, disk, 70*GB)
	send(t, sonarr, "DELETE", "/api/v3/episodefile/bulk", `{"episodeFileIds":[1,2]}`, nil)
	wantFree(t, disk, 90*GB)

	var series []sonarrSeries
	send(t, sonarr, "GET", "/api/v3/series", "", &series)
	if got := series[0].Seasons[0].Statistics; got.EpisodeFileCount != 1 || got.SizeOnDisk != 10*GB || got.TotalEpisodeCount != 3 {
		t.Errorf("season statistics = %+v, want 1 file of 10 GB out of 3 episodes", got)
	}
}

// Services that mount the same Disk see each other's changes.
func TestDisk_SharedBetweenServices(t *testing.T) {
	disk := NewDisk(100*GB, 0)
	radarr := NewRadarr(oneDisk(disk), Movie{Title: "Serenity", Size: 10 * GB})
	sonarr := NewSonarr(oneDisk(disk), Show{Title: "Firefly", Seasons: []Season{{1, 1, 10 * GB}}})

	send(t, radarr, "DELETE", "/api/v3/movie/1?deleteFiles=true", "", nil)
	var spaces []struct{ FreeSpace int64 }
	send(t, sonarr, "GET", "/api/v3/diskspace", "", &spaces)
	if len(spaces) != 1 || spaces[0].FreeSpace != 90*GB {
		t.Errorf("Sonarr reports %+v, want 90 GB free", spaces)
	}
}

func TestLab_RecordsRequests(t *testing.T) {
	lab := New(Entry{"radarr", NewRadarr(oneDisk(NewDisk(GB, 0)), Movie{Title: "Serenity"})})
	observed := 0
	lab.Observe(func(Request) { observed++ })

	send(t, lab, "GET", "/radarr/api/v3/movie", "", nil)
	send(t, lab, "DELETE", "/radarr/api/v3/movie/1?deleteFiles=true", "", nil)
	send(t, lab, "GET", "/plex/library", "", nil)

	changes := lab.Requests(Changes)
	want := Request{Service: "radarr", Method: "DELETE", URI: "/api/v3/movie/1?deleteFiles=true", Status: 200}
	if len(changes) != 1 || changes[0] != want {
		t.Errorf("changes = %+v, want only %+v", changes, want)
	}
	if got := lab.Requests(Unsupported); len(got) != 1 || got[0].URI != "/plex/library" {
		t.Errorf("unsupported requests = %+v, want only the one to Plex", got)
	}
	if observed != 3 {
		t.Errorf("observed %d requests, want 3", observed)
	}
}

func TestScenarios(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range Scenarios() {
		if seen[s.Name] {
			t.Errorf("scenario %q is listed twice", s.Name)
		}
		seen[s.Name] = true
		lab := s.Build()
		if len(lab.Entries()) == 0 {
			t.Errorf("scenario %q has no services", s.Name)
		}
		for _, e := range lab.Entries() {
			if got := send(t, lab, "GET", e.Path()+"/api/v3/diskspace", "", nil); got != http.StatusOK {
				t.Errorf("scenario %q: %s returned %d", s.Name, e.Name, got)
			}
		}
	}
	if _, err := FindScenario("missing"); err == nil {
		t.Error("FindScenario did not reject an unknown name")
	}
}
