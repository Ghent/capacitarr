package routes_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"capacitarr/internal/testutil"
)

// Invalid values must be reported as client errors, not as server errors.
func TestInvalidInput_Returns400(t *testing.T) {
	const rule = `"field": "title", "operator": "contains", "value": "Serenity"`

	tests := []struct{ name, method, path, body string }{
		{"overlay style", http.MethodPatch, "/api/preferences/sunset", `{"posterOverlayStyle": "invalid"}`},
		{"rule for unknown integration", http.MethodPost, "/api/custom-rules",
			`{"integrationId": 999, ` + rule + `, "effect": "lean_keep"}`},
		{"import rule effect", http.MethodPost, "/api/settings/import",
			`{"payload": {"version": 1, "rules": [{` + rule + `, "effect": "invalid"}]}, "sections": {"rules": true}}`},
		{"import integration type", http.MethodPost, "/api/settings/import",
			`{"payload": {"version": 1, "integrations": [{"name": "a", "url": "http://a", "type": "invalid"}]}, "sections": {"integrations": true}}`},
		{"import channel type", http.MethodPost, "/api/settings/import",
			`{"payload": {"version": 1, "notificationChannels": [{"name": "a", "type": "invalid"}]}, "sections": {"notificationChannels": true}}`},
		{"commit rule effect", http.MethodPost, "/api/settings/import/commit",
			`{"payload": {"version": 1, "rules": [{` + rule + `, "effect": "invalid"}]}, "sections": {"rules": true}}`},
		{"commit override for unknown integration", http.MethodPost, "/api/settings/import/commit",
			`{"payload": {"version": 1, "rules": [{` + rule + `, "effect": "lean_keep"}]}, "sections": {"rules": true}, "overrides": [{"index": 0, "integrationId": 999}]}`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := testutil.SetupTestServer(t, testutil.SetupTestDB(t))
			req := testutil.AuthenticatedRequest(t, tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Errorf("got %d, want 400: %s", rec.Code, rec.Body.String())
			}
		})
	}
}
