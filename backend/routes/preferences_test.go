package routes_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/testutil"
)

func TestGetPreferences(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	req := testutil.AuthenticatedRequest(t, http.MethodGet, "/api/preferences", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var pref db.PreferenceSet
	if err := json.Unmarshal(rec.Body.Bytes(), &pref); err != nil {
		t.Fatalf("Failed to parse: %v", err)
	}

	// Verify default values from seed
	if pref.DefaultDiskGroupMode != db.ModeDryRun {
		t.Errorf("Expected DefaultDiskGroupMode 'dry-run', got %q", pref.DefaultDiskGroupMode)
	}
	if pref.LogLevel != "info" {
		t.Errorf("Expected LogLevel 'info', got %q", pref.LogLevel)
	}
}

func TestSavePreferences(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	body := `{
		"defaultDiskGroupMode": "approval",
		"tiebreakerMethod": "name_asc",
		"logLevel": "debug",
		"pollIntervalSeconds": 60,
		"auditLogRetentionDays": 7
	}`

	req := testutil.AuthenticatedRequest(t, http.MethodPut, "/api/preferences", strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify persisted
	req = testutil.AuthenticatedRequest(t, http.MethodGet, "/api/preferences", nil)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	var pref db.PreferenceSet
	if err := json.Unmarshal(rec.Body.Bytes(), &pref); err != nil {
		t.Fatalf("Failed to parse: %v", err)
	}

	if pref.DefaultDiskGroupMode != db.ModeApproval {
		t.Errorf("Expected DefaultDiskGroupMode 'approval', got %q", pref.DefaultDiskGroupMode)
	}
	if pref.TiebreakerMethod != "name_asc" {
		t.Errorf("Expected TiebreakerMethod 'name_asc', got %q", pref.TiebreakerMethod)
	}
}

func TestSavePreferences_InvalidPayload(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	// Malformed JSON should be rejected
	body := `{invalid json}`
	req := testutil.AuthenticatedRequest(t, http.MethodPut, "/api/preferences", strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("Expected 400 for malformed JSON, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestSavePreferences_InvalidDiskGroupMode(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	body := `{
		"defaultDiskGroupMode": "invalid-mode",
		"tiebreakerMethod": "size_desc",
		"logLevel": "info"
	}`
	req := testutil.AuthenticatedRequest(t, http.MethodPut, "/api/preferences", strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("Expected 400 for invalid execution mode, got %d", rec.Code)
	}
}

func TestSavePreferences_InvalidLogLevel(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	body := `{
		"defaultDiskGroupMode": "dry-run",
		"tiebreakerMethod": "size_desc",
		"logLevel": "verbose"
	}`
	req := testutil.AuthenticatedRequest(t, http.MethodPut, "/api/preferences", strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("Expected 400 for invalid log level, got %d", rec.Code)
	}
}

func TestSavePreferences_InvalidTiebreaker(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	body := `{
		"defaultDiskGroupMode": "dry-run",
		"tiebreakerMethod": "random_order",
		"logLevel": "info"
	}`
	req := testutil.AuthenticatedRequest(t, http.MethodPut, "/api/preferences", strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("Expected 400 for invalid tiebreaker, got %d", rec.Code)
	}
}

func TestSavePreferences_InvalidPollInterval(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	body := `{
		"defaultDiskGroupMode": "dry-run",
		"tiebreakerMethod": "size_desc",
		"logLevel": "info",
		"pollIntervalSeconds": 30,
		"deletionQueueDelaySeconds": 30
	}`
	req := testutil.AuthenticatedRequest(t, http.MethodPut, "/api/preferences", strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("Expected 400 for poll interval below 60, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestSavePreferences_InvalidDeletionQueueDelay(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	body := `{
		"defaultDiskGroupMode": "dry-run",
		"tiebreakerMethod": "size_desc",
		"logLevel": "info",
		"pollIntervalSeconds": 60,
		"deletionQueueDelaySeconds": 5
	}`
	req := testutil.AuthenticatedRequest(t, http.MethodPut, "/api/preferences", strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("Expected 400 for deletion queue delay below 10, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestGetPreferences_Unauthenticated(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/preferences", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401, got %d", rec.Code)
	}
}

func TestPreferences_SessionLifetime(t *testing.T) {
	const put = `{"defaultDiskGroupMode":"dry-run","logLevel":"info"%s}`
	tests := []struct {
		name, method, path, body string
		status, want             int
	}{
		{"patch", http.MethodPatch, "/api/preferences/advanced", `{"sessionLifetimeDays":30}`, http.StatusOK, 30},
		{"patch invalid", http.MethodPatch, "/api/preferences/advanced", `{"sessionLifetimeDays":0}`, http.StatusBadRequest, 1},
		{"put", http.MethodPut, "/api/preferences", fmt.Sprintf(put, `,"sessionLifetimeDays":7`), http.StatusOK, 7},
		{"put invalid", http.MethodPut, "/api/preferences", fmt.Sprintf(put, `,"sessionLifetimeDays":9999`), http.StatusBadRequest, 1},
		{"put omitted", http.MethodPut, "/api/preferences", fmt.Sprintf(put, ""), http.StatusOK, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			database := testutil.SetupTestDB(t)
			e := testutil.SetupTestServer(t, database)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, testutil.AuthenticatedRequest(t, tt.method, tt.path, strings.NewReader(tt.body)))
			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tt.status, rec.Body.String())
			}
			pref := db.PreferenceSet{ID: 1}
			if err := database.FirstOrCreate(&pref).Error; err != nil {
				t.Fatalf("preferences: %v", err)
			}
			if pref.SessionLifetimeDays != tt.want {
				t.Errorf("stored = %d, want %d", pref.SessionLifetimeDays, tt.want)
			}
		})
	}
}
