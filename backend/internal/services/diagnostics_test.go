package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
)

const (
	diagTestKey    = "SECRETKEY0123456789abcdef"
	diagPublicHost = "sonarr.firefly-example.com"
)

type fakeDiagIntegrations struct {
	configs []db.IntegrationConfig
	err     error
}

func (f fakeDiagIntegrations) List() ([]db.IntegrationConfig, error) { return f.configs, f.err }

type fakeDiagGroups struct {
	groups []DiskGroupWithIntegrations
	sunset map[uint]bool
	err    error
}

func (f fakeDiagGroups) SunsetLinkedIntegrationIDs() (map[uint]bool, error) { return f.sunset, f.err }

func (f fakeDiagGroups) ListWithIntegrations() ([]DiskGroupWithIntegrations, error) {
	return f.groups, f.err
}

type fakeDiagSettings struct {
	prefs   db.PreferenceSet
	weights map[string]int
	err     error
}

func (f fakeDiagSettings) GetPreferences() (db.PreferenceSet, error) { return f.prefs, f.err }
func (f fakeDiagSettings) GetWeightMap() (map[string]int, error)     { return f.weights, f.err }

type fakeDiagChannels struct {
	channels []db.NotificationConfig
	err      error
}

func (f fakeDiagChannels) List() ([]db.NotificationConfig, error) { return f.channels, f.err }

func diagArrServer(t *testing.T, total int64) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("diagnostics sent a %s request", r.Method)
		}
		switch r.URL.Path {
		case "/api/v3/system/status":
			_, _ = w.Write([]byte(`{"version":"4.0.1.929"}`))
		case "/api/v3/diskspace":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"path": "/media", "totalSpace": total, "freeSpace": 0}})
		case "/api/v3/rootfolder":
			_, _ = w.Write([]byte(`[{"path":"/media/library"},{"path":"/media/` + diagTestKey + `\nInjected: line"}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func generateDiag(t *testing.T, ints fakeDiagIntegrations, groups fakeDiagGroups, timeout time.Duration) string {
	t.Helper()
	integrations.RegisterAllFactories()
	svc := NewDiagnosticsService(ints, groups, fakeDiagSettings{}, fakeDiagChannels{})
	svc.timeout = timeout
	return svc.Generate(BuildInfo{Version: "v9.9.9", Commit: "abc", BuildDate: "today"}).Report
}

func assertContains(t *testing.T, report string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(report, want) {
			t.Errorf("report is missing %q:\n%s", want, report)
		}
	}
}

func TestDiagnostics_OneBrokenAppDoesNotHideOthers(t *testing.T) {
	good := diagArrServer(t, 0)
	other := diagArrServer(t, 2<<40)
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(bad.Close)
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(slow.Close)
	t.Cleanup(func() { close(release) }) // Runs before slow.Close, which waits for requests.

	report := generateDiag(t, fakeDiagIntegrations{configs: []db.IntegrationConfig{
		{ID: 7, Type: "sonarr", Name: "My private name", URL: good.URL, APIKey: diagTestKey, Enabled: true},
		{ID: 3, Type: "radarr", URL: other.URL, APIKey: diagTestKey, Enabled: true},
		{ID: 4, Type: "radarr", URL: bad.URL, APIKey: diagTestKey, Enabled: true},
		{ID: 5, Type: "plex", URL: slow.URL, APIKey: diagTestKey, Enabled: true},
		{ID: 6, Type: "emby", URL: bad.URL, APIKey: diagTestKey, Enabled: false},
	}}, fakeDiagGroups{groups: []DiskGroupWithIntegrations{{
		DiskGroup: db.DiskGroup{MountPath: "/media", Mode: "dry-run", ThresholdPct: 85, TargetPct: 75, RecycleBins: []db.RecycleBin{
			{IntegrationID: 7, Name: "My private name"}, {IntegrationID: 3, Name: "My private name", Unknown: true},
		}, MissingData: []db.MissingData{{IntegrationID: 5, Name: "My private name", Kind: integrations.EnrichCapLabels}}},
		Integrations: []IntegrationInfo{{ID: 7}, {ID: 3}},
	}}, sunset: map[uint]bool{7: true}}, time.Second)

	assertContains(t, report,
		"Version: v9.9.9",
		"App version: 4.0.1.929",
		"/media: 0 B free of 0 B",
		"/media: 0 B free of 2.0 TiB",
		"/media/library",
		"Radarr #2\n",
		"Status: failed: HTTP status 502",
		"Status: checks did not finish within 1s",
		"Status: disabled (not checked)",
		"Integrations: Sonarr #1, Radarr #1",
		"Paused: the recycle bin is on in Sonarr #1",
		"Paused: the recycle bin setting could not be read in Radarr #1",
		"Paused: no labels from Plex #1",
		"Whole shows only: yes (forced by sunset mode, saved as no)",
		"Status: disabled (not checked)\n  Collection deletion: no",
	)
	for _, banned := range []string{diagTestKey, "My private name", "\nInjected"} {
		if strings.Contains(report, banned) {
			t.Errorf("report contains %q:\n%s", banned, report)
		}
	}
}

func TestDiagnostics_DatabaseErrorsKeepTheRest(t *testing.T) {
	boom := errors.New("boom")
	svc := NewDiagnosticsService(fakeDiagIntegrations{err: boom}, fakeDiagGroups{err: boom}, fakeDiagSettings{err: boom}, fakeDiagChannels{err: boom})
	assertContains(t, svc.Generate(BuildInfo{Version: "v9.9.9"}).Report, "Version: v9.9.9",
		"== Integrations ==\nCould not be read", "== Disk groups ==\nCould not be read",
		"== Notifications ==\nCould not be read", "== Settings ==\nPreferences could not be read", "Scoring weights: could not be read")
}

// Every preference must change the report. If this fails for a new preference,
// add it to writeSettings, or skip it here with the reason.
func TestDiagnostics_ReportsEveryPreference(t *testing.T) {
	skip := map[string]bool{"ID": true, "UpdatedAt": true} // Not settings.
	report := func(p db.PreferenceSet) string {
		var b strings.Builder
		svc := NewDiagnosticsService(nil, nil, fakeDiagSettings{prefs: p}, nil)
		svc.writeSettings(func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) })
		return b.String()
	}
	before := report(db.PreferenceSet{})
	for _, field := range reflect.VisibleFields(reflect.TypeFor[db.PreferenceSet]()) {
		if skip[field.Name] {
			continue
		}
		var p db.PreferenceSet
		v := reflect.ValueOf(&p).Elem().FieldByIndex(field.Index)
		switch {
		case v.Kind() == reflect.Bool:
			v.SetBool(true)
		case v.CanInt():
			v.SetInt(4242)
		case v.Kind() == reflect.String:
			v.SetString("different")
		default:
			t.Fatalf("%s: teach this test about %s", field.Name, v.Kind())
		}
		if report(p) == before {
			t.Errorf("preference %s is not in the diagnostics report", field.Name)
		}
	}
}

func TestDiagnostics_SettingsAndChannelsHideFreeText(t *testing.T) {
	off := false
	svc := NewDiagnosticsService(fakeDiagIntegrations{}, fakeDiagGroups{},
		fakeDiagSettings{
			prefs:   db.PreferenceSet{SunsetLabel: "PRIVATE-label", SavedLabel: "capacitarr-saved"},
			weights: map[string]int{"file_size": 9},
		},
		fakeDiagChannels{channels: []db.NotificationConfig{
			{Type: "discord", Name: "PRIVATE-name", WebhookURL: "https://discord.com/api/webhooks/1/PRIVATE-token", Enabled: true, NotificationLevel: "normal", OverrideError: &off},
			{Type: "apprise", AppriseTags: "PRIVATE-tag", NotificationLevel: "off"},
		}})
	report := svc.Generate(BuildInfo{}).Report
	assertContains(t, report, "Sunset label: changed", "Saved label: default", "File Size: 9", "Rating: not saved (default",
		"Discord #1\n  Enabled: yes\n  Level: normal\n  URL set: yes\n  Overrides: error off",
		"Apprise #1\n  Enabled: no\n  Level: off\n  URL set: no\n  Tags set: yes\n  Overrides: none")
	for _, banned := range []string{"PRIVATE", "discord.com"} {
		if strings.Contains(report, banned) {
			t.Errorf("report contains %q:\n%s", banned, report)
		}
	}
}

// Every app type fails with a real connection error, which repeats the host.
func TestDiagnostics_NoSecretsWhenConnectionsFail(t *testing.T) {
	types := []string{"sonarr", "radarr", "lidarr", "readarr", "plex", "tautulli", "seerr", "jellyfin", "emby", "jellystat", "tracearr"}
	configs := make([]db.IntegrationConfig, 0, len(types))
	for i, intType := range types {
		configs = append(configs, db.IntegrationConfig{
			ID: uint(i + 1), Type: intType, APIKey: diagTestKey, Enabled: true,
			// Port 1 on a name reserved to never resolve.
			URL: "https://user:hunter2pass@" + diagPublicHost + ".invalid:1/account?apikey=" + diagTestKey,
		})
	}
	report := generateDiag(t, fakeDiagIntegrations{configs: configs}, fakeDiagGroups{}, 20*time.Second)
	assertContains(t, report, "Address: https://[public address]:1/...")
	if n := strings.Count(report, "Status: failed: "); n != len(configs) {
		t.Errorf("got %d failures, want %d:\n%s", n, len(configs), report)
	}
	for _, banned := range []string{diagTestKey, "firefly-example", "hunter2pass", "user", "account"} {
		if strings.Contains(report, banned) {
			t.Errorf("report contains %q:\n%s", banned, report)
		}
	}
}

func TestReportError(t *testing.T) {
	refused := httptest.NewServer(http.NotFoundHandler())
	refusedURL := refused.URL
	refused.Close()
	_, refusedErr := integrations.DoAPIRequest(refusedURL, "", "")

	untrusted := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(untrusted.Close)
	_, certErr := integrations.DoAPIRequest(untrusted.URL, "", "")

	plain := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(plain.Close)
	_, schemeErr := integrations.DoAPIRequest(strings.Replace(plain.URL, "http:", "https:", 1), "", "")

	tests := []struct {
		err  error
		want string
	}{
		{refusedErr, "connection refused"},
		{certErr, "TLS certificate not trusted"},
		{schemeErr, "TLS failed (the app may be using http instead of https)"},
		{errors.New("unauthorized: invalid API key or token"), "unauthorized (check the API key)"},
		{errors.New("unexpected status: 404"), "HTTP status 404"},
		{&url.Error{Op: "Get", URL: "https://" + diagPublicHost, Err: errors.New(diagPublicHost)}, "other error (see the container logs)"},
	}
	for _, tt := range tests {
		if tt.err == nil {
			t.Errorf("no error produced for %q", tt.want)
			continue
		}
		if got := reportError(tt.err); got != tt.want {
			t.Errorf("reportError(%v) = %q, want %q", tt.err, got, tt.want)
		}
	}
}

func TestReportAddress(t *testing.T) {
	tests := map[string]string{
		"http://sonarr:8989":                  "http://sonarr:8989",
		"http://localhost:8989/sonarr":        "http://localhost:8989/sonarr",
		"http://192.168.1.20:8989":            "http://192.168.1.20:8989",
		"http://100.100.1.2:8989":             "http://100.100.1.2:8989",
		"http://[fd00::1]:8989":               "http://[fd00::1]:8989",
		"http://host.docker.internal:8989":    "http://host.docker.internal:8989",
		"http://nas.local":                    "http://nas.local",
		"https://sonarr.example.com":          "https://[public address]",
		"https://example.com:8443/bob/sonarr": "https://[public address]:8443/...",
		"http://8.8.8.8:8989":                 "http://[public address]:8989",
		"http://134744072":                    "http://[public address]",
		"http://0x08080808":                   "http://[public address]",
		"http://[2001:4860:4860::8888]:80":    "http://[public address]:80",
		"http://[::ffff:8.8.8.8]":             "http://[public address]",
		"http://nas.local.example.com":        "http://[public address]",
		"sonarr:8989":                         "[invalid URL]",
		"":                                    "[invalid URL]",
	}
	for in, want := range tests {
		if got := reportAddress(in); got != want {
			t.Errorf("reportAddress(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReportAddress_DropsCredentials(t *testing.T) {
	u := url.URL{Scheme: "http", User: url.UserPassword("bob", "pw"), Host: "sonarr:8989", Path: "/tv", RawQuery: "apikey=abc", Fragment: "frag"}
	if got := reportAddress(u.String()); got != "http://sonarr:8989/tv" {
		t.Errorf("got %q", got)
	}
}

func TestReportPath(t *testing.T) {
	tests := map[string]string{
		"/media/tv":                     "/media/tv",
		`H:\Movies`:                     `H:\Movies`,
		`\\nas\media`:                   `\\nas\media`,
		`\\files.example.com\media`:     `\\[public address]\media`,
		"//files.example.com/media":     "//[public address]/media",
		"/media\n== Integrations ==\nx": "/media?== Integrations ==?x",
	}
	for in, want := range tests {
		if got := reportPath(in); got != want {
			t.Errorf("reportPath(%q) = %q, want %q", in, got, want)
		}
	}
}
