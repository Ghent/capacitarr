package routes_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/testutil"
)

func TestUpdateDiskGroup_WithOverride(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	group := db.DiskGroup{
		MountPath:    "/mnt/media",
		TotalBytes:   1000000000000, // 1 TB
		UsedBytes:    800000000000,
		ThresholdPct: 85.0,
		TargetPct:    75.0,
	}
	if err := database.Create(&group).Error; err != nil {
		t.Fatalf("Failed to create disk group: %v", err)
	}

	body := `{"thresholdPct": 90, "targetPct": 80, "totalBytesOverride": 500000000000}`
	req := testutil.AuthenticatedRequest(t, http.MethodPut, fmt.Sprintf("/api/disk-groups/%d", group.ID), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var updated db.DiskGroup
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}
	if updated.ThresholdPct != 90 {
		t.Errorf("expected threshold 90, got %f", updated.ThresholdPct)
	}
	if updated.TargetPct != 80 {
		t.Errorf("expected target 80, got %f", updated.TargetPct)
	}
	if updated.TotalBytesOverride == nil || *updated.TotalBytesOverride != 500000000000 {
		t.Errorf("expected override 500000000000, got %v", updated.TotalBytesOverride)
	}
}

func TestUpdateDiskGroup_ClearOverride(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	override := int64(500000000000)
	group := db.DiskGroup{
		MountPath:          "/mnt/media",
		TotalBytes:         1000000000000,
		UsedBytes:          800000000000,
		TotalBytesOverride: &override,
		ThresholdPct:       85.0,
		TargetPct:          75.0,
	}
	if err := database.Create(&group).Error; err != nil {
		t.Fatalf("Failed to create disk group: %v", err)
	}

	// Send null to clear the override
	body := `{"thresholdPct": 85, "targetPct": 75, "totalBytesOverride": null}`
	req := testutil.AuthenticatedRequest(t, http.MethodPut, fmt.Sprintf("/api/disk-groups/%d", group.ID), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var updated db.DiskGroup
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}
	if updated.TotalBytesOverride != nil {
		t.Errorf("expected override nil after clear, got %v", updated.TotalBytesOverride)
	}
}

func TestUpdateDiskGroup_NegativeOverrideRejected(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	group := db.DiskGroup{
		MountPath:    "/mnt/media",
		TotalBytes:   1000000000000,
		UsedBytes:    800000000000,
		ThresholdPct: 85.0,
		TargetPct:    75.0,
	}
	if err := database.Create(&group).Error; err != nil {
		t.Fatalf("Failed to create disk group: %v", err)
	}

	body := `{"thresholdPct": 85, "targetPct": 75, "totalBytesOverride": -100}`
	req := testutil.AuthenticatedRequest(t, http.MethodPut, fmt.Sprintf("/api/disk-groups/%d", group.ID), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("Expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestUpdateDiskGroup_WithoutOverride(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	group := db.DiskGroup{
		MountPath:    "/mnt/media",
		TotalBytes:   1000000000000,
		UsedBytes:    800000000000,
		ThresholdPct: 85.0,
		TargetPct:    75.0,
	}
	if err := database.Create(&group).Error; err != nil {
		t.Fatalf("Failed to create disk group: %v", err)
	}

	// Omit totalBytesOverride entirely — should still work
	body := `{"thresholdPct": 90, "targetPct": 80}`
	req := testutil.AuthenticatedRequest(t, http.MethodPut, fmt.Sprintf("/api/disk-groups/%d", group.ID), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var updated db.DiskGroup
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}
	if updated.ThresholdPct != 90 {
		t.Errorf("expected threshold 90, got %f", updated.ThresholdPct)
	}
}

func TestListDiskGroups_IncludesOverride(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	override := int64(500000000000)
	database.Create(&db.DiskGroup{
		MountPath: "/mnt/a", TotalBytes: 1000000000000, UsedBytes: 500000000000,
		TotalBytesOverride: &override, ThresholdPct: 85, TargetPct: 75,
	})
	database.Create(&db.DiskGroup{
		MountPath: "/mnt/b", TotalBytes: 2000000000000, UsedBytes: 1000000000000,
		ThresholdPct: 85, TargetPct: 75,
	})

	req := testutil.AuthenticatedRequest(t, http.MethodGet, "/api/disk-groups", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var groups []db.DiskGroup
	if err := json.Unmarshal(rec.Body.Bytes(), &groups); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}
	if len(groups) != 2 {
		t.Fatalf("Expected 2 groups, got %d", len(groups))
	}

	// First group should have override
	if groups[0].TotalBytesOverride == nil || *groups[0].TotalBytesOverride != 500000000000 {
		t.Errorf("expected first group override 500000000000, got %v", groups[0].TotalBytesOverride)
	}
	// Second group should have no override
	if groups[1].TotalBytesOverride != nil {
		t.Errorf("expected second group no override, got %v", groups[1].TotalBytesOverride)
	}
}

func TestDiskChoices(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)
	group := db.DiskGroup{MountPath: "/media", TotalBytes: 1000, UsedBytes: 900, ThresholdPct: 85, TargetPct: 75, AwaitingDiskChoice: true}
	if err := database.Create(&group).Error; err != nil {
		t.Fatal(err)
	}
	for id, kind := range map[uint]string{1: "radarr", 2: "sonarr"} {
		if err := database.Create(&db.IntegrationConfig{ID: id, Type: kind, Name: kind, URL: "http://localhost", APIKey: "key"}).Error; err != nil {
			t.Fatal(err)
		}
		if err := database.Create(&db.DiskGroupIntegration{DiskGroupID: group.ID, IntegrationID: id}).Error; err != nil {
			t.Fatal(err)
		}
	}

	send := func(method, id, body string, want int, out any) {
		t.Helper()
		req := testutil.AuthenticatedRequest(t, method, "/api/disk-groups/"+id+"/disks", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s returned %d, want %d: %s", method, body, rec.Code, want, rec.Body.String())
		}
		if out != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	id := fmt.Sprint(group.ID)

	var users []map[string]any
	send(http.MethodGet, id, "", http.StatusOK, &users)
	if len(users) != 2 || users[1]["name"] != "sonarr" || users[1]["diskNumber"] != 1.0 || users[1]["confirmed"] != false {
		t.Errorf("users = %v", users)
	}
	send(http.MethodGet, "99", "", http.StatusNotFound, nil)
	send(http.MethodGet, "x", "", http.StatusBadRequest, nil)
	send(http.MethodPut, "99", `[]`, http.StatusNotFound, nil)
	send(http.MethodPut, id, `{}`, http.StatusBadRequest, nil)
	send(http.MethodPut, id, `[{"integrationId":1,"diskNumber":1}]`, http.StatusBadRequest, nil)
	send(http.MethodPut, id, `[{"integrationId":1,"diskNumber":1},{"integrationId":1,"diskNumber":2}]`, http.StatusBadRequest, nil)

	var groups []db.DiskGroup
	send(http.MethodPut, id, `[{"integrationId":1,"diskNumber":1},{"integrationId":2,"diskNumber":2}]`, http.StatusOK, &groups)
	if len(groups) != 2 || groups[0].AwaitingDiskChoice || groups[1].DiskNumber != 2 {
		t.Errorf("groups = %+v, want two that are not paused", groups)
	}
}

func TestResumeCleanup(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e, reg := testutil.SetupTestServerWithRegistry(t, database)
	group := db.DiskGroup{MountPath: "/media", TotalBytes: 1000, UsedBytes: 900, ThresholdPct: 85, TargetPct: 75}
	if err := database.Create(&group).Error; err != nil {
		t.Fatal(err)
	}
	integration := db.IntegrationConfig{Type: "radarr", Name: "Radarr", URL: "http://localhost", APIKey: "key"}
	if err := database.Create(&integration).Error; err != nil {
		t.Fatal(err)
	}
	stuck := db.StuckDeletion{DiskGroupID: group.ID, IntegrationID: integration.ID, ExternalID: "1", MediaType: "movie", MediaName: "Serenity"}
	reg.DiskGroup.PauseForStuckDeletion(stuck)

	for id, want := range map[string]int{
		"x":                  http.StatusBadRequest,
		"99":                 http.StatusNotFound,
		fmt.Sprint(group.ID): http.StatusNoContent,
	} {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, testutil.AuthenticatedRequest(t, http.MethodPost, "/api/disk-groups/"+id+"/resume", nil))
		if rec.Code != want {
			t.Errorf("resume %q returned %d, want %d: %s", id, rec.Code, want, rec.Body.String())
		}
	}

	if left := reg.DiskGroup.ListStuckDeletions(); len(left) != 0 {
		t.Errorf("unconfirmed deletions left: %+v", left)
	}
}
