package routes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"capacitarr/internal/testutil"
)

func TestGetMetricsHistory(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	req := testutil.AuthenticatedRequest(t, http.MethodGet, "/api/metrics/history", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp []any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("Failed to parse response as array: %v", err)
	}

	// Empty DB should return an empty array
	if resp == nil {
		t.Error("Expected non-nil array response")
	}
}

func TestGetMetricsHistory_WithResolution(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	for _, resolution := range []string{"raw", "hourly", "daily", "weekly"} {
		t.Run(resolution, func(t *testing.T) {
			req := testutil.AuthenticatedRequest(t, http.MethodGet, "/api/metrics/history?resolution="+resolution, nil)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("Expected 200 for resolution=%s, got %d: %s", resolution, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestGetWorkerStats(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	req := testutil.AuthenticatedRequest(t, http.MethodGet, "/api/worker/stats", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}
}

func TestGetLifetimeStats(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	req := testutil.AuthenticatedRequest(t, http.MethodGet, "/api/lifetime-stats", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}
}

func TestGetDashboardStats(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	req := testutil.AuthenticatedRequest(t, http.MethodGet, "/api/dashboard-stats", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestMetricsRoutes_RequireAuth(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	endpoints := []string{
		"/api/metrics/history",
		"/api/worker/stats",
		"/api/lifetime-stats",
		"/api/dashboard-stats",
		"/api/dashboard-history",
	}

	for _, endpoint := range endpoints {
		t.Run(endpoint, func(t *testing.T) {
			req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, endpoint, nil)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Errorf("Expected 401 for unauthenticated request to %s, got %d", endpoint, rec.Code)
			}
		})
	}
}

func TestGetDashboardHistory_Range(t *testing.T) {
	e := testutil.SetupTestServer(t, testutil.SetupTestDB(t))

	for query, want := range map[string]int{
		"": http.StatusOK, "?range=90d": http.StatusOK,
		"?range=91d": http.StatusBadRequest, "?range=-1d": http.StatusBadRequest, "?range=all": http.StatusBadRequest,
	} {
		req := testutil.AuthenticatedRequest(t, http.MethodGet, "/api/dashboard-history"+query, nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("range %q: expected %d, got %d: %s", query, want, rec.Code, rec.Body.String())
		}
	}
}
