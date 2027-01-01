package integrations

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDeleteArr answers like an *arr app that has one item with the given files.
type fakeDeleteArr struct {
	mu       sync.Mutex
	files    []int
	owner    string // Field with the item's ID in a file
	noItem   bool   // The item is not in the library
	bulk     http.HandlerFunc
	remove   http.HandlerFunc
	requests []string
}

func (f *fakeDeleteArr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	bulk, remove := f.bulk, f.remove
	if r.Method == http.MethodDelete {
		f.requests = append(f.requests, r.URL.String())
	}
	f.mu.Unlock()
	switch {
	case strings.HasSuffix(r.URL.Path, "/bulk"):
		bulk(w, r)
	case r.Method == http.MethodDelete:
		remove(w, r)
	case strings.HasSuffix(r.URL.Path, "file"):
		f.mu.Lock()
		defer f.mu.Unlock()
		files := make([]map[string]int, len(f.files))
		for i, id := range f.files {
			files[i] = map[string]int{"id": id, f.owner: 4}
		}
		_ = json.NewEncoder(w).Encode(files)
	default:
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.noItem {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte("{}"))
	}
}

func (f *fakeDeleteArr) set(files []int, noItem bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files, f.noItem = files, noItem
}

func fakeMovie(t *testing.T) (*fakeDeleteArr, *RadarrClient) {
	t.Helper()
	f := &fakeDeleteArr{owner: "movieId", files: []int{7, 8}}
	f.bulk = func(http.ResponseWriter, *http.Request) { f.set(nil, false) }
	f.remove = func(http.ResponseWriter, *http.Request) { f.set(nil, true) }
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, NewRadarrClient(srv.URL, "key")
}

var (
	serenity    = MediaItem{ExternalID: "4", Type: MediaTypeMovie, Title: "Serenity"}
	fastDeletes = DeleteOptions{CheckInterval: 5 * time.Millisecond, StallTimeout: 100 * time.Millisecond}
)

func TestArrDeletion_DeletesFilesBeforeTheItem(t *testing.T) {
	for _, tt := range []struct {
		app, owner string
		item       MediaItem
		client     func(url string) MediaDeleter
		want       []string
	}{
		{"radarr", "movieId", serenity, func(url string) MediaDeleter { return NewRadarrClient(url, "key") },
			[]string{"/api/v3/moviefile/bulk", "/api/v3/movie/4?deleteFiles=true&addImportExclusion=true"}},
		{"sonarr", "seriesId", MediaItem{ExternalID: "4", Type: MediaTypeShow, Title: "Firefly"}, func(url string) MediaDeleter { return NewSonarrClient(url, "key") },
			[]string{"/api/v3/episodefile/bulk", "/api/v3/series/4?deleteFiles=true&addImportListExclusion=true"}},
		{"lidarr", "artistId", MediaItem{ExternalID: "4", Type: MediaTypeArtist, Title: "Serenity Soundtrack"}, func(url string) MediaDeleter { return NewLidarrClient(url, "key") },
			[]string{"/api/v1/trackfile/bulk", "/api/v1/artist/4?deleteFiles=true&addImportListExclusion=true"}},
	} {
		t.Run(tt.app, func(t *testing.T) {
			f, _ := fakeMovie(t)
			f.owner = tt.owner
			srv := httptest.NewServer(f)
			defer srv.Close()
			opts := fastDeletes
			opts.AddImportExclusion = true
			if err := tt.client(srv.URL).DeleteMediaItem(tt.item, opts); err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(f.requests) != fmt.Sprint(tt.want) {
				t.Errorf("requests = %v, want %v", f.requests, tt.want)
			}
		})
	}
}

func TestArrDeletion_FailedFilesKeepTheItem(t *testing.T) {
	f, client := fakeMovie(t)
	f.bulk = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }
	err := client.DeleteMediaItem(serenity, fastDeletes)
	if err == nil || errors.Is(err, ErrDeletionStuck) || len(f.requests) != 1 {
		t.Errorf("error = %v after %v, want a failure after one request", err, f.requests)
	}
}

func TestArrDeletion_UnknownItemIsAnError(t *testing.T) {
	f, client := fakeMovie(t)
	f.set(nil, true)
	if err := client.DeleteMediaItem(serenity, fastDeletes); err == nil || len(f.requests) != 0 {
		t.Errorf("error = %v after %v, want an error and no requests", err, f.requests)
	}
}

// Without an answer, the files show whether the app is still deleting.
func TestArrDeletion_NoAnswer(t *testing.T) {
	hang := func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // Or the server does not notice that the client is gone
		<-r.Context().Done()
	}
	proxyTimeout := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusGatewayTimeout) }
	for name, bulk := range map[string]http.HandlerFunc{"request hangs": hang, "proxy gives up": proxyTimeout} {
		t.Run(name, func(t *testing.T) {
			t.Run("files disappear slowly", func(t *testing.T) {
				f, client := fakeMovie(t)
				opts := fastDeletes
				opts.StallTimeout = time.Second // A busy computer can be late by more than fastDeletes allows
				f.bulk = func(w http.ResponseWriter, r *http.Request) {
					go func() { // Longer in total than the stall timeout
						time.Sleep(opts.StallTimeout * 6 / 10)
						f.set([]int{8}, false)
						time.Sleep(opts.StallTimeout * 6 / 10)
						f.set([]int{99}, false) // A new file does not count
					}()
					bulk(w, r)
				}
				if err := client.DeleteMediaItem(serenity, opts); err != nil {
					t.Error(err)
				}
			})
			t.Run("nothing happens", func(t *testing.T) {
				f, client := fakeMovie(t)
				f.bulk = bulk
				if err := client.DeleteMediaItem(serenity, fastDeletes); !errors.Is(err, ErrDeletionStuck) {
					t.Errorf("error = %v, want ErrDeletionStuck", err)
				}
				if len(f.requests) != 1 {
					t.Errorf("requests = %v, want no repeated deletion", f.requests)
				}
				if left, err := client.FilesLeft(serenity); err != nil || left != 2 {
					t.Errorf("FilesLeft = %d, %v; want 2", left, err)
				}
			})
			t.Run("shutdown", func(t *testing.T) {
				f, client := fakeMovie(t)
				f.bulk = bulk
				stop := make(chan struct{})
				close(stop)
				opts := DeleteOptions{Cancel: stop}
				if err := client.DeleteMediaItem(serenity, opts); !errors.Is(err, ErrDeletionInterrupted) {
					t.Errorf("error = %v, want ErrDeletionInterrupted", err)
				}
			})
		})
	}
}

func TestArrDeletion_RemovalOfTheItem(t *testing.T) {
	fail := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }
	t.Run("is repeated", func(t *testing.T) {
		f, client := fakeMovie(t)
		tries := 0
		f.remove = func(w http.ResponseWriter, r *http.Request) {
			if tries++; tries < removeAttempts {
				fail(w, r)
			}
		}
		if err := client.DeleteMediaItem(serenity, fastDeletes); err != nil {
			t.Error(err)
		}
	})
	t.Run("worked although the answer is an error", func(t *testing.T) {
		f, client := fakeMovie(t)
		f.remove = func(w http.ResponseWriter, r *http.Request) { f.set(nil, true); fail(w, r) }
		if err := client.DeleteMediaItem(serenity, fastDeletes); err != nil {
			t.Error(err)
		}
	})
	t.Run("fails", func(t *testing.T) {
		f, client := fakeMovie(t)
		f.remove = fail
		if err := client.DeleteMediaItem(serenity, fastDeletes); !errors.Is(err, ErrItemNotRemoved) {
			t.Errorf("error = %v, want ErrItemNotRemoved", err)
		}
	})
}
