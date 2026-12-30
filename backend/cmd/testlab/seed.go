package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"time"

	"capacitarr/internal/testlab"
)

// The sign-in for the throwaway instance. It is not a secret.
const (
	username = "testlab"
	password = "testlab-throwaway"
)

const waitTimeout = 60 * time.Second

// seed sets up a new Capacitarr through its public API: it connects the scenario's
// services, turns on live deletions, and puts every disk group in the given mode.
func seed(ctx context.Context, app, services, mode string, scenario testlab.Scenario) error {
	c, err := newClient(app)
	if err != nil {
		return err
	}
	log.Print("Waiting for Capacitarr to start...")
	if err := c.waitFor(ctx, "Capacitarr to start", func() (bool, error) {
		err := c.send(ctx, http.MethodGet, "/health", nil, nil)
		return err == nil, nil //nolint:nilerr // It fails until the app is up
	}); err != nil {
		return err
	}
	// The first sign-in creates the account.
	if err := c.send(ctx, http.MethodPost, "/auth/login", object{"username": username, "password": password}, nil); err != nil {
		return err
	}

	engine := object{"deletionsEnabled": true, "defaultDiskGroupMode": mode}
	if err := c.send(ctx, http.MethodPatch, "/preferences/engine", engine, nil); err != nil {
		return err
	}
	advanced := object{"checkForUpdates": false, "deletionQueueDelaySeconds": 10}
	if err := c.send(ctx, http.MethodPatch, "/preferences/advanced", advanced, nil); err != nil {
		return err
	}
	for _, entry := range scenario.Build().Entries() {
		if err := c.send(ctx, http.MethodPost, "/integrations", object{
			"type": entry.Type(), "name": entry.Name, "url": services + entry.Path(), "apiKey": testlab.APIKey,
		}, nil); err != nil {
			return err
		}
	}

	// This finds the disks and acts on them right away, except in sunset mode, which
	// does nothing until each disk group has a sunset threshold.
	if err := c.runEngine(ctx); err != nil {
		return err
	}
	if mode == "sunset" {
		if err := c.setSunsetThresholds(ctx); err != nil {
			return err
		}
		if err := c.runEngine(ctx); err != nil {
			return err
		}
	}

	fmt.Printf("Ready: %s, %s mode. %s\nSign in as %s with password %s\n",
		scenario.Name, mode, scenario.Summary, username, password)
	return nil
}

type object map[string]any

// client calls Capacitarr's API.
type client struct {
	base string
	http *http.Client
}

func newClient(app string) (*client, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	return &client{
		base: strings.TrimSuffix(app, "/") + "/api/v1",
		http: &http.Client{Jar: jar, Timeout: 30 * time.Second},
	}, nil
}

// send makes a request and decodes the response into out, if given.
func (c *client) send(ctx context.Context, method, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body)) //nolint:gosec // G704: the URL is a flag set by whoever runs this test tool
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req) //nolint:gosec // G704: see above
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("%s %s returned %d: %s", method, path, resp.StatusCode, data)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

func (c *client) setSunsetThresholds(ctx context.Context) error {
	var groups []struct {
		ID           uint    `json:"id"`
		ThresholdPct float64 `json:"thresholdPct"`
		TargetPct    float64 `json:"targetPct"`
	}
	if err := c.send(ctx, http.MethodGet, "/disk-groups", nil, &groups); err != nil {
		return err
	}
	for _, g := range groups {
		update := object{
			"thresholdPct": g.ThresholdPct, "targetPct": g.TargetPct, "mode": "sunset",
			"sunsetPct": g.TargetPct - 15, // Must be below the target
		}
		if err := c.send(ctx, http.MethodPut, fmt.Sprintf("/disk-groups/%d", g.ID), update, nil); err != nil {
			return err
		}
	}
	return nil
}

// runEngine starts an engine run and waits until it is complete. Capacitarr ignores
// the request while another run is active.
func (c *client) runEngine(ctx context.Context) error {
	if err := c.waitFor(ctx, "the engine to be idle", func() (bool, error) {
		var stats struct {
			IsRunning bool `json:"isRunning"`
		}
		err := c.send(ctx, http.MethodGet, "/worker/stats", nil, &stats)
		return !stats.IsRunning, err
	}); err != nil {
		return err
	}
	before, err := c.completedRuns(ctx)
	if err != nil {
		return err
	}
	if err := c.send(ctx, http.MethodPost, "/engine/run", nil, nil); err != nil {
		return err
	}
	return c.waitFor(ctx, "the engine run", func() (bool, error) {
		runs, err := c.completedRuns(ctx)
		return runs > before, err
	})
}

func (c *client) completedRuns(ctx context.Context) (int, error) {
	var runs []json.RawMessage
	err := c.send(ctx, http.MethodGet, "/engine/history?range=1h", nil, &runs)
	return len(runs), err
}

func (c *client) waitFor(ctx context.Context, what string, done func() (bool, error)) error {
	ctx, cancel := context.WithTimeout(ctx, waitTimeout)
	defer cancel()
	for {
		if ok, err := done(); err != nil || ok {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("gave up waiting for %s: %w", what, ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}
