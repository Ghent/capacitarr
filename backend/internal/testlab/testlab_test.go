package testlab

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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
	mounts := []Mount{{Path: "/", Disk: root}, {Path: "/media", Disk: media}, {Path: "/media/tv", Disk: tv}}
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
		return NewSonarr(oneDisk(NewDisk(100*GB, 0)), Show{Title: "Firefly", Seasons: []Season{{Number: 1, Episodes: 2, EpisodeSize: GB}}})
	}
	for _, tt := range []struct {
		name              string
		service           Service
		method, uri, body string
		want              int
	}{
		{"unknown movie", newRadarr(), "DELETE", "/api/v3/movie/99", "", 404},
		{"invalid boolean", newRadarr(), "DELETE", "/api/v3/movie/1?deleteFiles=maybe", "", 400},
		{"get an unknown movie", newRadarr(), "GET", "/api/v3/movie/99", "", 404},
		{"files without a movie", newRadarr(), "GET", "/api/v3/moviefile", "", 400},
		{"files of an unknown movie", newRadarr(), "GET", "/api/v3/moviefile?movieId=99", "", 200},
		{"bulk delete of no movie files", newRadarr(), "DELETE", "/api/v3/moviefile/bulk", `{"movieFileIds":[]}`, 400},
		{"get an unknown series", newSonarr(), "GET", "/api/v3/series/99", "", 404},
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
	sonarr := NewSonarr(oneDisk(disk), Show{Title: "Firefly", Seasons: []Season{{Number: 1, Episodes: 3, EpisodeSize: 10 * GB}}})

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

// The two ways to delete behave as on the real apps while the disk is slow or refuses:
// only the one that deletes files waits for them and reports an error.
func TestLab_BeforeDelete(t *testing.T) {
	for _, tt := range []struct {
		name, item, files, bulkBody string
		service                     func(Storage) Service
	}{
		{"radarr", "/api/v3/movie/1", "/api/v3/moviefile?movieId=1", `{"movieFileIds":[1]}`, func(s Storage) Service {
			return NewRadarr(s, Movie{Title: "Serenity", Size: 10 * GB})
		}},
		{"sonarr", "/api/v3/series/1", "/api/v3/episodefile?seriesId=1", `{"episodeFileIds":[1]}`, func(s Storage) Service {
			return NewSonarr(s, Show{Title: "Firefly", Seasons: []Season{{Number: 1, Episodes: 1, EpisodeSize: 10 * GB}}})
		}},
	} {
		bulk, _, _ := strings.Cut(tt.files, "?")
		start := func(fn func(string) error) (*Lab, *Disk) {
			disk := NewDisk(100*GB, 0)
			lab := New(Entry{tt.name, tt.service(oneDisk(disk))})
			lab.BeforeDelete(fn)
			return lab, disk
		}
		uri := "/" + tt.name

		t.Run(tt.name+" whole item", func(t *testing.T) {
			release := make(chan struct{})
			lab, disk := start(func(string) error { <-release; return nil })
			if got := send(t, lab, "DELETE", uri+tt.item+"?deleteFiles=true", "", nil); got != 200 {
				t.Errorf("status = %d, want 200", got)
			}
			if got := send(t, lab, "GET", uri+tt.item, "", nil); got != 404 {
				t.Errorf("the item is still in the library (status %d)", got)
			}
			wantFree(t, disk, 90*GB)
			close(release)
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
				if _, free := disk.Space(); free == 100*GB {
					return
				}
			}
			t.Error("the files were never deleted")
		})

		t.Run(tt.name+" files", func(t *testing.T) {
			release, waiting, answer := make(chan struct{}), make(chan struct{}), make(chan int)
			lab, disk := start(func(string) error { close(waiting); <-release; return nil })
			go func() { answer <- send(t, lab, "DELETE", uri+bulk+"/bulk", tt.bulkBody, nil) }()
			<-waiting
			var files []struct{ ID int }
			send(t, lab, "GET", uri+tt.files, "", &files)
			if len(files) != 1 {
				t.Errorf("%d files listed during the deletion, want 1", len(files))
			}
			wantFree(t, disk, 90*GB)
			close(release)
			if got := <-answer; got != 200 {
				t.Errorf("status = %d, want 200", got)
			}
			wantFree(t, disk, 100*GB)
			send(t, lab, "GET", uri+tt.files, "", &files)
			if got := send(t, lab, "GET", uri+tt.item, "", nil); len(files) != 0 || got != 200 {
				t.Errorf("%d files listed and item status %d, want 0 and 200", len(files), got)
			}
		})

		t.Run(tt.name+" refused", func(t *testing.T) {
			refused := make(chan struct{}, 2)
			lab, disk := start(func(string) error { refused <- struct{}{}; return errors.New("permission denied") })
			if got := send(t, lab, "DELETE", uri+bulk+"/bulk", tt.bulkBody, nil); got != 500 {
				t.Errorf("status of deleting the files = %d, want 500", got)
			}
			var files []struct{ ID int }
			send(t, lab, "GET", uri+tt.files, "", &files)
			if len(files) != 1 {
				t.Errorf("%d files listed after the error, want 1", len(files))
			}
			if got := send(t, lab, "DELETE", uri+tt.item+"?deleteFiles=true", "", nil); got != 200 {
				t.Errorf("status of deleting the item = %d, want 200", got)
			}
			<-refused
			<-refused
			wantFree(t, disk, 90*GB)
		})
	}
}

// A file in the recycle bin is gone from the library, but still takes up space.
func TestArr_RecycleBin(t *testing.T) {
	for _, tt := range []struct {
		name, bin            string
		binUsed              int64 // Used space on the disk at /bin before the deletion
		wantMedia, wantBin   int64 // Free space afterwards
		wantStatus, wantLeft int
	}{
		{"off", "", 0, 100 * GB, 100 * GB, 200, 0},
		{"on the same disk", "/media/.recycle", 0, 90 * GB, 100 * GB, 200, 0},
		{"on another disk", "/bin", 0, 100 * GB, 90 * GB, 200, 0},
		{"on another disk that is full", "/bin", 95 * GB, 90 * GB, 5 * GB, 500, 1},
	} {
		for _, app := range []string{"radarr", "sonarr"} {
			t.Run(tt.name+", "+app, func(t *testing.T) {
				media, bin := NewDisk(100*GB, 0), NewDisk(100*GB, tt.binUsed)
				storage := Storage{
					Mounts:      []Mount{{Path: "/media", Disk: media}, {Path: "/bin", Disk: bin}},
					RootFolders: []string{"/media/library"},
					RecycleBin:  tt.bin,
				}
				var service Service
				var files, bulk, body string
				if app == "radarr" {
					service = NewRadarr(storage, Movie{Title: "Serenity", Size: 10 * GB})
					files, bulk, body = "/api/v3/moviefile?movieId=1", "/api/v3/moviefile/bulk", `{"movieFileIds":[1]}`
				} else {
					service = NewSonarr(storage, Show{Title: "Firefly", Seasons: []Season{{Number: 1, Episodes: 1, EpisodeSize: 10 * GB}}})
					files, bulk, body = "/api/v3/episodefile?seriesId=1", "/api/v3/episodefile/bulk", `{"episodeFileIds":[1]}`
				}

				var config struct {
					RecycleBin            string
					RecycleBinCleanupDays int
				}
				send(t, service, "GET", "/api/v3/config/mediamanagement", "", &config)
				if config.RecycleBin != tt.bin || config.RecycleBinCleanupDays != 7 {
					t.Errorf("config = %+v, want the bin %q and 7 days", config, tt.bin)
				}
				if got := send(t, service, "DELETE", bulk, body, nil); got != tt.wantStatus {
					t.Errorf("status = %d, want %d", got, tt.wantStatus)
				}
				var left []struct{ ID int }
				send(t, service, "GET", files, "", &left)
				if len(left) != tt.wantLeft {
					t.Errorf("%d files listed, want %d", len(left), tt.wantLeft)
				}
				wantFree(t, media, tt.wantMedia)
				wantFree(t, bin, tt.wantBin)
			})
		}
	}
}

func TestLab_FailRequests(t *testing.T) {
	lab := New(Entry{"radarr", NewRadarr(oneDisk(NewDisk(100*GB, 0)), Movie{Title: "Serenity", Size: GB})})
	lab.FailRequests(Changes)
	if got := send(t, lab, "DELETE", "/radarr/api/v3/movie/1", "", nil); got != 500 {
		t.Errorf("status = %d, want 500", got)
	}
	lab.FailRequests(nil)
	if got := send(t, lab, "GET", "/radarr/api/v3/movie/1", "", nil); got != 200 {
		t.Errorf("status = %d, want the movie to be still there", got)
	}
}

// Services that mount the same Disk see each other's changes.
func TestDisk_SharedBetweenServices(t *testing.T) {
	disk := NewDisk(100*GB, 0)
	radarr := NewRadarr(oneDisk(disk), Movie{Title: "Serenity", Size: 10 * GB})
	sonarr := NewSonarr(oneDisk(disk), Show{Title: "Firefly", Seasons: []Season{{Number: 1, Episodes: 1, EpisodeSize: 10 * GB}}})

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
			uri := "/api/v3/diskspace"
			if e.Type() == "plex" {
				uri = "/library/sections?X-Plex-Token=" + APIKey
			}
			if got := send(t, lab, "GET", e.Path()+uri, "", nil); got != http.StatusOK {
				t.Errorf("scenario %q: %s returned %d", s.Name, e.Name, got)
			}
		}
	}
	if _, err := FindScenario("missing"); err == nil {
		t.Error("FindScenario did not reject an unknown name")
	}
}
