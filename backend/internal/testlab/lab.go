// Package testlab provides fake media services that behave like the real ones,
// so that Capacitarr can delete for real without risking any media.
//
// A [Lab] serves one or more fake services over HTTP. The services keep state:
// deleting an item removes it from later responses and frees space on its
// [Disk]. The lab records every request, so a test can check what was deleted
// and that nothing else was touched.
//
// Go tests start a lab with the labtest package. cmd/testlab serves the same
// labs to a real Capacitarr container. Both can use the predefined [Scenarios].
//
// Two rules keep the fakes honest:
//   - They follow the upstream source of the real service, not Capacitarr's
//     clients. Response types are declared here instead of reused, so a mistake
//     in a client cannot hide itself.
//   - They never guess. A request that a fake does not support gets a 501, which
//     labtest reports as a test failure.
//
// To add a service, implement [Service] and use it in a scenario. Embed arr if it
// is another *arr app. To add a scenario, add it to the list in scenarios.go.
package testlab

import (
	"bytes"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
)

// APIKey is the key that every fake service accepts. It is not a secret.
const APIKey = "testlab-key"

// Service is a fake media service.
type Service interface {
	http.Handler
	// Type is Capacitarr's integration type for the service, such as "radarr".
	Type() string
}

// Entry is a service and its name in a lab.
type Entry struct {
	Name string // Unique in the lab, and usable as a URL path segment
	Service
}

// Path is where the lab serves the service, like a real service's URL base.
func (e Entry) Path() string { return "/" + e.Name }

// Request is a request that a service received.
type Request struct {
	Service string // The entry's name, or empty if no service matched
	Method  string
	URI     string // Path and query, without the entry's path
	Body    string
	Status  int
}

// Lab serves a set of fake services, each at its own path, and records their
// requests.
type Lab struct {
	entries []Entry
	mux     *http.ServeMux

	mu       sync.Mutex
	requests []Request
	observer func(Request)
	fail     func(Request) bool
}

// New creates a lab with the given services.
func New(entries ...Entry) *Lab {
	l := &Lab{entries: entries, mux: http.NewServeMux()}
	for _, e := range entries {
		l.mux.Handle(e.Path()+"/", l.record(e.Name, http.StripPrefix(e.Path(), e.Service)))
	}
	l.mux.Handle("/", l.record("", http.HandlerFunc(unsupported)))
	return l
}

func (l *Lab) ServeHTTP(w http.ResponseWriter, r *http.Request) { l.mux.ServeHTTP(w, r) }

// Entries returns the services in the lab.
func (l *Lab) Entries() []Entry { return slices.Clone(l.entries) }

// Observe calls fn after every request from now on.
func (l *Lab) Observe(fn func(Request)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.observer = fn
}

// BeforeDelete calls fn before any service deletes a file from now on, with the folder
// of the movie or show. While fn runs, the file is still on the disk and the service
// keeps answering. If fn returns an error, the file stays.
//
// This makes deletions slow, stuck, or fail, like a real disk does. The difference
// between the endpoints then shows, as seen on Radarr 7.1.2 and Sonarr 4.0.20: one
// that deletes files answers when they are gone, and reports an error. One that
// deletes a whole movie or show answers at once, and never reports an error.
func (l *Lab) BeforeDelete(fn func(path string) error) {
	for _, e := range l.entries {
		if s, ok := e.Service.(interface {
			setBeforeDelete(fn func(path string) error)
		}); ok {
			s.setBeforeDelete(fn)
		}
	}
}

// SetRecycleBin changes the recycle bin folder of a service. An empty path turns the
// bin off. See Storage.RecycleBin.
func (l *Lab) SetRecycleBin(service, path string) {
	for _, e := range l.entries {
		if s, ok := e.Service.(interface{ setRecycleBin(path string) }); ok && e.Name == service {
			s.setRecycleBin(path)
			return
		}
	}
	panic("testlab: no service with a recycle bin is named " + service)
}

// FailRequests answers requests that match with a 500 from now on, without passing
// them to the service. Pass nil to stop.
func (l *Lab) FailRequests(match func(Request) bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fail = match
}

// Requests returns the requests so far that satisfy every filter, oldest first.
func (l *Lab) Requests(filters ...func(Request) bool) []Request {
	l.mu.Lock()
	defer l.mu.Unlock()
	var found []Request
	for _, r := range l.requests {
		if !slices.ContainsFunc(filters, func(keep func(Request) bool) bool { return !keep(r) }) {
			found = append(found, r)
		}
	}
	return found
}

// Changes matches requests that may change something.
func Changes(r Request) bool { return r.Method != http.MethodGet }

// Unsupported matches requests that a fake does not implement.
func Unsupported(r Request) bool { return r.Status == http.StatusNotImplemented }

func (l *Lab) record(service string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "could not read the request body", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))

		uri := r.URL.RequestURI()
		if service != "" {
			uri = strings.TrimPrefix(uri, "/"+service)
		}
		req := Request{Service: service, Method: r.Method, URI: uri, Body: string(body)}
		l.mu.Lock()
		fail := l.fail
		l.mu.Unlock()

		status := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		if fail != nil && fail(req) {
			http.Error(status, "testlab: this request is set to fail", http.StatusInternalServerError)
		} else {
			next.ServeHTTP(status, r)
		}

		req.Status = status.status
		l.mu.Lock()
		l.requests = append(l.requests, req)
		observer := l.observer
		l.mu.Unlock()
		if observer != nil {
			observer(req)
		}
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(status int) {
	s.status = status
	s.ResponseWriter.WriteHeader(status)
}

func unsupported(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "testlab: this request is not implemented", http.StatusNotImplemented)
}
