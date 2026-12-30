package testlab

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Storage describes the disks an *arr app can see.
type Storage struct {
	Mounts []Mount
	// RootFolders are the library folders. The default is one per mount, at its path.
	RootFolders []string
}

// arr holds what the *arr apps have in common. An app embeds it and adds its own
// endpoints with handle.
type arr struct {
	kind    string
	prefix  string // API prefix, such as "/api/v3"
	storage Storage
	mux     *http.ServeMux
	mu      sync.Mutex // Held while an endpoint runs, so endpoints can use the library freely
}

func newArr(kind, prefix, version string, storage Storage) *arr {
	if len(storage.RootFolders) == 0 {
		for _, m := range storage.Mounts {
			storage.RootFolders = append(storage.RootFolders, m.Path)
		}
	}
	a := &arr{kind: kind, prefix: prefix, storage: storage, mux: http.NewServeMux()}
	a.mux.HandleFunc("/", unsupported)
	a.handle("GET", "/system/status", reply(map[string]any{"appName": kind, "version": version}))
	a.handle("GET", "/diskspace", a.diskSpace)
	a.handle("GET", "/rootfolder", a.rootFolders)
	a.handle("GET", "/qualityprofile", reply([]map[string]any{{"id": qualityProfileID, "name": "HD-1080p"}}))
	a.handle("GET", "/language", reply([]language{english}))
	a.handle("GET", "/tag", reply([]any{}))
	return a
}

// Type implements Service.
func (a *arr) Type() string { return a.kind }

// ServeHTTP implements Service. Like the real apps, it accepts the key in the
// query string or in either header.
func (a *arr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("apikey")
	if key == "" {
		key = r.Header.Get("X-Api-Key")
	}
	if key == "" {
		key = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	}
	if key != APIKey {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	a.mux.ServeHTTP(w, r)
}

// endpoint handles an API request. It returns the JSON response, or nil for an
// empty one. An apiError sets the status.
type endpoint func(r *http.Request) (any, error)

type apiError struct {
	status  int
	message string
}

func (e apiError) Error() string { return e.message }

func (a *arr) handle(method, path string, fn endpoint) {
	a.mux.HandleFunc(method+" "+a.prefix+path, func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		body, err := fn(r)
		a.mu.Unlock()

		status := http.StatusOK
		if err != nil {
			status = http.StatusInternalServerError
			var e apiError
			if errors.As(err, &e) {
				status = e.status
			}
			body = map[string]string{"message": err.Error()}
		}
		if body == nil {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body) // The client is gone if this fails
	})
}

// reply is an endpoint that always returns the same response.
func reply(body any) endpoint {
	return func(*http.Request) (any, error) { return body, nil }
}

func (a *arr) diskSpace(*http.Request) (any, error) {
	type space struct {
		Path       string `json:"path"`
		Label      string `json:"label"`
		FreeSpace  int64  `json:"freeSpace"`
		TotalSpace int64  `json:"totalSpace"`
	}
	spaces := make([]space, len(a.storage.Mounts))
	for i, m := range a.storage.Mounts {
		total, free := m.Disk.Space()
		spaces[i] = space{Path: m.Path, FreeSpace: free, TotalSpace: total}
	}
	return spaces, nil
}

func (a *arr) rootFolders(*http.Request) (any, error) {
	type folder struct {
		ID         int    `json:"id"`
		Path       string `json:"path"`
		Accessible bool   `json:"accessible"`
		FreeSpace  int64  `json:"freeSpace"`
	}
	folders := make([]folder, len(a.storage.RootFolders))
	for i, path := range a.storage.RootFolders {
		_, free := a.disk(path).Space()
		folders[i] = folder{ID: i + 1, Path: path, Accessible: true, FreeSpace: free}
	}
	return folders, nil
}

func (a *arr) disk(path string) *Disk { return diskAt(a.storage.Mounts, path) }

// itemPath returns the folder of an item, in the first root folder by default.
func (a *arr) itemPath(rootFolder, title string, year int) string {
	if rootFolder == "" {
		rootFolder = a.storage.RootFolders[0]
	} else if !slices.Contains(a.storage.RootFolders, rootFolder) {
		panic(fmt.Sprintf("testlab: %s has no root folder %s", a.kind, rootFolder))
	}
	return fmt.Sprintf("%s/%s (%d)", strings.TrimSuffix(rootFolder, "/"), title, year)
}

// qualityProfileID is the only quality profile.
const qualityProfileID = 1

type language struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

var english = language{ID: 1, Name: "English"}

type rating struct {
	Votes int     `json:"votes"`
	Value float64 `json:"value"`
}

// pathID reads an ID from the path. The real routes only match numbers.
func pathID(r *http.Request) (int, error) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		return 0, apiError{http.StatusNotFound, "NotFound"}
	}
	return id, nil
}

// queryBool reads an optional true/false parameter.
func queryBool(r *http.Request, name string) (bool, error) {
	switch value := strings.ToLower(r.URL.Query().Get(name)); value {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, apiError{http.StatusBadRequest, fmt.Sprintf("The value '%s' is not valid for %s.", value, name)}
	}
}

func timestamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }
