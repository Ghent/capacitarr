package apishape

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

//go:embed recorded/*.json
var recorded embed.FS

// Recording holds the shapes of an app's answers.
type Recording struct {
	App     string           `json:"app"`
	Version string           `json:"version"` // Version of the app that sent them
	Answers map[string]Shape `json:"answers"` // By the path of the request
}

// Load returns the saved recording of a real app.
func Load(app string) (Recording, error) {
	data, err := recorded.ReadFile("recorded/" + app + ".json")
	if err != nil {
		return Recording{}, err
	}
	var r Recording
	if err := json.Unmarshal(data, &r); err != nil {
		return Recording{}, fmt.Errorf("parse the recording of %s: %w", app, err)
	}
	return r, nil
}

// Answer returns the shape of the answer to a request. With several, it has the fields
// of all of them, for clients that read different answers into the same type.
func (r Recording) Answer(paths ...string) (Shape, error) {
	merged := Shape{}
	for _, path := range paths {
		shape, ok := r.Answers[path]
		if !ok {
			return nil, fmt.Errorf("the recording of %s has no answer to %s", r.App, path)
		}
		for field := range shape {
			for _, kind := range shape.types(field) {
				merged.addType(field, kind)
			}
		}
	}
	return merged, nil
}

// Apps returns the names of the apps that can be recorded.
func Apps() []string { return slices.Sorted(maps.Keys(apps)) }

// Limits for a request that needs an ID. Some items have nothing to show, such as a
// movie without a file, so more of them are tried.
const (
	maxSamples = 5
	maxTries   = 25
)

var placeholder = regexp.MustCompile(`\{[a-z]+\}`)

// Record asks a running app, or a fake, for every answer that our clients read. It
// only sends GET requests, and keeps no values except the app's version.
func Record(ctx context.Context, name, url, key string) (Recording, error) {
	app, ok := apps[name]
	if !ok {
		return Recording{}, fmt.Errorf("cannot record %q, only %s", name, strings.Join(Apps(), ", "))
	}
	c := client{url: strings.TrimRight(url, "/"), header: app.keyHeader, key: key, answers: map[string][][]byte{}}

	answer, err := c.get(ctx, app.version.path)
	if err != nil {
		return Recording{}, err
	}
	versions, err := app.version.pick(answer)
	if err != nil {
		return Recording{}, fmt.Errorf("read the version of %s: %w", name, err)
	}
	if len(versions) != 1 || versions[0] == "" {
		return Recording{}, fmt.Errorf("the app does not tell its version, so it may not be %s", name)
	}
	// Plex adds a build hash after a dash.
	version, _, _ := strings.Cut(versions[0], "-")

	r := Recording{App: name, Version: version, Answers: map[string]Shape{}}
	for _, request := range app.requests {
		if r.Answers[request.path], err = c.shapeOf(ctx, request); err != nil {
			return Recording{}, err
		}
	}
	return r, nil
}

type client struct {
	url, header, key string
	answers          map[string][][]byte // Earlier answers, by the path of their request
}

// shapeOf merges the answers for several items if the request needs an ID.
func (c client) shapeOf(ctx context.Context, r request) (Shape, error) {
	shape := Shape{}
	if r.ids.path == "" {
		answer, err := c.get(ctx, r.path)
		if err != nil {
			return nil, err
		}
		c.answers[r.path] = [][]byte{answer}
		return shape, shape.add(answer)
	}

	var ids []string
	for _, list := range c.answers[r.ids.path] {
		found, err := r.ids.pick(list)
		if err != nil {
			return nil, err
		}
		ids = append(ids, found...)
	}
	samples := 0
	for _, id := range ids[:min(len(ids), maxTries)] {
		answer, err := c.get(ctx, placeholder.ReplaceAllLiteralString(r.path, id))
		if err != nil {
			return nil, err
		}
		c.answers[r.path] = append(c.answers[r.path], answer)
		if err := shape.add(answer); err != nil {
			return nil, err
		}
		if strings.TrimSpace(string(answer)) != "[]" {
			samples++
		}
		if samples == maxSamples {
			break
		}
	}
	if samples == 0 {
		return nil, fmt.Errorf("the library has nothing to record for %s", r.path)
	}
	return shape, nil
}

func (c client) get(ctx context.Context, path string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set(c.header, c.key)
	req.Header.Set("Accept", "application/json")

	// A redirect would send the key to another address.
	noRedirects := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noRedirects.Do(req)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(resp.Body)
	if err := errors.Join(err, resp.Body.Close()); err != nil {
		return nil, fmt.Errorf("read the answer to %s: %w", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the answer to %s has status %d", path, resp.StatusCode)
	}
	return body, nil
}
