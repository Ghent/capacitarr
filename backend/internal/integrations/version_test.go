package integrations

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGetVersion(t *testing.T) {
	tests := []struct {
		name, path, body string
		client           func(url string) VersionReporter
	}{
		{"sonarr", "/api/v3/system/status", `{"version":"1.2.3"}`, func(u string) VersionReporter { return NewSonarrClient(u, "k") }},
		{"radarr", "/api/v3/system/status", `{"version":"1.2.3"}`, func(u string) VersionReporter { return NewRadarrClient(u, "k") }},
		{"lidarr", "/api/v1/system/status", `{"version":"1.2.3"}`, func(u string) VersionReporter { return NewLidarrClient(u, "k") }},
		{"readarr", "/api/v1/system/status", `{"version":"1.2.3"}`, func(u string) VersionReporter { return NewReadarrClient(u, "k") }},
		{"plex", "/identity", `{"MediaContainer":{"version":"1.2.3"}}`, func(u string) VersionReporter { return NewPlexClient(u, "k") }},
		{"jellyfin", "/System/Info", `{"Version":"1.2.3"}`, func(u string) VersionReporter { return NewJellyfinClient(u, "k") }},
		{"emby", "/System/Info", `{"Version":"1.2.3"}`, func(u string) VersionReporter { return NewEmbyClient(u, "k") }},
		{"tautulli", "/api/v2", `{"response":{"result":"success","data":{"tautulli_version":"1.2.3"}}}`, func(u string) VersionReporter { return NewTautulliClient(u, "k") }},
		{"seerr", "/api/v1/status", `{"version":"1.2.3"}`, func(u string) VersionReporter { return NewSeerrClient(u, "k") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := tt.body
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tt.path {
					t.Errorf("path = %q, want %q", r.URL.Path, tt.path)
				}
				_ = json.NewEncoder(w).Encode(json.RawMessage(body))
			}))
			defer srv.Close()

			got, err := tt.client(srv.URL).GetVersion()
			if err != nil || got != "1.2.3" {
				t.Errorf("GetVersion() = %q, %v", got, err)
			}
			body = `{}`
			if _, err := tt.client(srv.URL).GetVersion(); err == nil {
				t.Error("expected an error when the version is missing")
			}
		})
	}
}
