package routes_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/testutil"
)

func TestDiagnostics_RequiresAuth(t *testing.T) {
	e := testutil.SetupTestServer(t, testutil.SetupTestDB(t))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/diagnostics", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("Expected 401, got %d", rec.Code)
	}
}

func TestDiagnostics_ReportsFailureWithoutSavingIt(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	cfg := db.IntegrationConfig{Type: "sonarr", Name: "Firefly", URL: srv.URL, APIKey: "0123456789abcdef", Enabled: true}
	if err := database.Create(&cfg).Error; err != nil {
		t.Fatalf("Failed to create integration: %v", err)
	}

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, testutil.AuthenticatedRequest(t, http.MethodGet, "/api/diagnostics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Report string `json:"report"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}
	if !strings.Contains(resp.Report, "Sonarr #1") || !strings.Contains(resp.Report, "failed: unauthorized") {
		t.Errorf("Unexpected report:\n%s", resp.Report)
	}

	var after db.IntegrationConfig
	if err := database.First(&after, cfg.ID).Error; err != nil {
		t.Fatalf("Failed to reload integration: %v", err)
	}
	if after.LastError != "" || after.ConsecutiveFailures != 0 || !after.UpdatedAt.Equal(cfg.UpdatedAt) {
		t.Errorf("The report changed the saved integration: %+v", after)
	}
}
