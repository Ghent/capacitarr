package routes_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/engine"
	"capacitarr/internal/integrations"
	"capacitarr/internal/services"
	"capacitarr/internal/testutil"
)

// ---------- tests ----------

func TestListApprovalQueue(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e, reg := testutil.SetupTestServerWithRegistry(t, database)

	// Seed integration + queue items
	ic := db.IntegrationConfig{
		Type: "sonarr", Name: "Test", URL: "http://localhost:8989", APIKey: "key",
	}
	if err := database.Create(&ic).Error; err != nil {
		t.Fatalf("Failed to seed integration: %v", err)
	}

	for i, name := range []string{"Serenity", "Serenity 2", "Serenity 3"} {
		item := db.ApprovalQueueItem{
			MediaName: name, MediaType: "movie",
			SizeBytes: 1000000 * int64(i+1), IntegrationID: ic.ID,
			ExternalID: fmt.Sprintf("%d", i+1), Status: db.StatusPending,
		}
		if err := database.Create(&item).Error; err != nil {
			t.Fatalf("Failed to seed queue item: %v", err)
		}
	}

	reg.Preview.SetLibrary(services.Library{Items: []integrations.MediaItem{{IntegrationID: ic.ID, ExternalID: "1", Year: 2005}}})

	req := testutil.AuthenticatedRequest(t, http.MethodGet, "/api/approval-queue", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var items []db.ApprovalQueueItem
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	if len(items) != 3 {
		t.Errorf("Expected 3 items, got %d", len(items))
	}
	for _, item := range items {
		if want := map[string]int{"1": 2005}[item.ExternalID]; item.Year != want {
			t.Errorf("%s: year = %d, want %d", item.MediaName, item.Year, want)
		}
	}
}

func TestListApprovalQueue_FilterByStatus(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	ic := db.IntegrationConfig{
		Type: "sonarr", Name: "Test", URL: "http://localhost:8989", APIKey: "key",
	}
	database.Create(&ic)

	// Create one pending and one rejected
	database.Create(&db.ApprovalQueueItem{
		MediaName: "Serenity", MediaType: "movie",
		SizeBytes: 1000, IntegrationID: ic.ID, ExternalID: "1", Status: db.StatusPending,
	})
	snoozed := time.Now().Add(24 * time.Hour)
	database.Create(&db.ApprovalQueueItem{
		MediaName: "Serenity 2", MediaType: "movie",
		SizeBytes: 2000, IntegrationID: ic.ID, ExternalID: "2",
		Status: db.StatusRejected, SnoozedUntil: &snoozed,
	})

	req := testutil.AuthenticatedRequest(t, http.MethodGet, "/api/approval-queue?status=pending", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var items []db.ApprovalQueueItem
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	if len(items) != 1 {
		t.Errorf("Expected 1 pending item, got %d", len(items))
	}
	if len(items) > 0 && items[0].MediaName != "Serenity" {
		t.Errorf("Expected 'Serenity', got %q", items[0].MediaName)
	}
}

func TestApproveQueueItem(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	// Enable deletions
	database.Model(&db.PreferenceSet{}).Where("id = 1").Update("deletions_enabled", true)

	ic := db.IntegrationConfig{
		Type: "sonarr", Name: "Test", URL: "http://localhost:8989", APIKey: "key",
	}
	database.Create(&ic)

	item := db.ApprovalQueueItem{
		MediaName: "Serenity", MediaType: "movie",
		SizeBytes: 5000000, IntegrationID: ic.ID, ExternalID: "42", Status: db.StatusPending,
		UserInitiated: true, // only a manual delete can have no disk group
	}
	database.Create(&item)

	req := testutil.AuthenticatedRequest(t,
		http.MethodPost,
		fmt.Sprintf("/api/approval-queue/%d/approve", item.ID),
		nil,
	)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify status changed
	var approved db.ApprovalQueueItem
	database.First(&approved, item.ID)
	if approved.Status != db.StatusApproved {
		t.Errorf("Expected status %q, got %q", db.StatusApproved, approved.Status)
	}
}

// Only one deletion of an item can be queued at a time. The refused approval must
// stay pending, so that the user can try again.
func TestApproveQueueItem_AlreadyBeingDeleted(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	ic := db.IntegrationConfig{
		Type: "radarr", Name: "Test", URL: "http://localhost:7878", APIKey: "key",
	}
	database.Create(&ic)

	var second db.ApprovalQueueItem
	for i, want := range []int{http.StatusOK, http.StatusConflict} {
		second = db.ApprovalQueueItem{
			MediaName: "Serenity", MediaType: "movie",
			SizeBytes: 5000000, IntegrationID: ic.ID, ExternalID: "42", Status: db.StatusPending,
			UserInitiated: true, // only a manual delete can have no disk group
		}
		if err := database.Create(&second).Error; err != nil {
			t.Fatal(err)
		}
		req := testutil.AuthenticatedRequest(t,
			http.MethodPost, fmt.Sprintf("/api/approval-queue/%d/approve", second.ID), nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("approval %d: got %d, want %d: %s", i+1, rec.Code, want, rec.Body.String())
		}
	}

	database.First(&second, second.ID)
	if second.Status != db.StatusPending {
		t.Errorf("refused approval is %q, want %q", second.Status, db.StatusPending)
	}
}

func TestApproveQueueItem_DeletionsDisabled(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	// Ensure deletions are disabled — approval should still succeed
	// (the DeletionService will dry-delete via ForceDryRun)
	database.Model(&db.PreferenceSet{}).Where("id = 1").Update("deletions_enabled", false)

	ic := db.IntegrationConfig{
		Type: "sonarr", Name: "Test", URL: "http://localhost:8989", APIKey: "key",
	}
	database.Create(&ic)

	item := db.ApprovalQueueItem{
		MediaName: "Serenity", MediaType: "movie",
		SizeBytes: 1000, IntegrationID: ic.ID, ExternalID: "1", Status: db.StatusPending,
		UserInitiated: true, // only a manual delete can have no disk group
	}
	database.Create(&item)

	req := testutil.AuthenticatedRequest(t,
		http.MethodPost,
		fmt.Sprintf("/api/approval-queue/%d/approve", item.ID),
		nil,
	)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200 (approve with dry-run simulation), got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify status changed to approved
	var approved db.ApprovalQueueItem
	database.First(&approved, item.ID)
	if approved.Status != db.StatusApproved {
		t.Errorf("Expected status %q, got %q", db.StatusApproved, approved.Status)
	}
}

func TestApproveQueueItem_NotFound(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	database.Model(&db.PreferenceSet{}).Where("id = 1").Update("deletions_enabled", true)

	req := testutil.AuthenticatedRequest(t,
		http.MethodPost,
		"/api/approval-queue/99999/approve",
		nil,
	)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("Expected 404, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestApproveQueueItem_InvalidID(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	req := testutil.AuthenticatedRequest(t,
		http.MethodPost,
		"/api/approval-queue/abc/approve",
		nil,
	)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("Expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRejectQueueItem(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	ic := db.IntegrationConfig{
		Type: "sonarr", Name: "Test", URL: "http://localhost:8989", APIKey: "key",
	}
	database.Create(&ic)

	item := db.ApprovalQueueItem{
		MediaName: "Serenity", MediaType: "movie",
		SizeBytes: 3000000, IntegrationID: ic.ID, ExternalID: "10", Status: db.StatusPending,
	}
	database.Create(&item)

	req := testutil.AuthenticatedRequest(t,
		http.MethodPost,
		fmt.Sprintf("/api/approval-queue/%d/reject", item.ID),
		nil,
	)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify status changed
	var rejected db.ApprovalQueueItem
	database.First(&rejected, item.ID)
	if rejected.Status != db.StatusRejected {
		t.Errorf("Expected status %q, got %q", db.StatusRejected, rejected.Status)
	}
	if rejected.SnoozedUntil == nil {
		t.Error("Expected SnoozedUntil to be set after rejection")
	}
}

func TestUnsnoozeQueueItem(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	ic := db.IntegrationConfig{
		Type: "sonarr", Name: "Test", URL: "http://localhost:8989", APIKey: "key",
	}
	database.Create(&ic)

	snoozed := time.Now().Add(24 * time.Hour)
	item := db.ApprovalQueueItem{
		MediaName: "Serenity", MediaType: "movie",
		SizeBytes: 2000000, IntegrationID: ic.ID, ExternalID: "20",
		Status: db.StatusRejected, SnoozedUntil: &snoozed,
	}
	database.Create(&item)

	req := testutil.AuthenticatedRequest(t,
		http.MethodPost,
		fmt.Sprintf("/api/approval-queue/%d/unsnooze", item.ID),
		nil,
	)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify status changed back to pending
	var unsnoozed db.ApprovalQueueItem
	database.First(&unsnoozed, item.ID)
	if unsnoozed.Status != db.StatusPending {
		t.Errorf("Expected status %q, got %q", db.StatusPending, unsnoozed.Status)
	}
}

func TestUnsnoozeQueueItem_NotRejected(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	ic := db.IntegrationConfig{
		Type: "sonarr", Name: "Test", URL: "http://localhost:8989", APIKey: "key",
	}
	database.Create(&ic)

	item := db.ApprovalQueueItem{
		MediaName: "Serenity", MediaType: "movie",
		SizeBytes: 1000, IntegrationID: ic.ID, ExternalID: "1", Status: db.StatusPending,
	}
	database.Create(&item)

	req := testutil.AuthenticatedRequest(t,
		http.MethodPost,
		fmt.Sprintf("/api/approval-queue/%d/unsnooze", item.ID),
		nil,
	)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("Expected 400 for unsnooze on non-rejected item, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestDismissQueueItem_Pending(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	ic := db.IntegrationConfig{
		Type: "sonarr", Name: "Test", URL: "http://localhost:8989", APIKey: "key",
	}
	database.Create(&ic)

	item := db.ApprovalQueueItem{
		MediaName: "Firefly", MediaType: "show",
		SizeBytes: 5000000, IntegrationID: ic.ID, ExternalID: "1", Status: db.StatusPending,
	}
	database.Create(&item)

	req := testutil.AuthenticatedRequest(t,
		http.MethodDelete,
		fmt.Sprintf("/api/approval-queue/%d", item.ID),
		nil,
	)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify item was deleted
	var count int64
	database.Model(&db.ApprovalQueueItem{}).Where("id = ?", item.ID).Count(&count)
	if count != 0 {
		t.Errorf("Expected item to be deleted, but it still exists")
	}
}

func TestDismissQueueItem_Rejected(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	ic := db.IntegrationConfig{
		Type: "sonarr", Name: "Test", URL: "http://localhost:8989", APIKey: "key",
	}
	database.Create(&ic)

	snoozed := time.Now().Add(24 * time.Hour)
	item := db.ApprovalQueueItem{
		MediaName: "Serenity", MediaType: "movie",
		SizeBytes: 3000000, IntegrationID: ic.ID, ExternalID: "2",
		Status: db.StatusRejected, SnoozedUntil: &snoozed,
	}
	database.Create(&item)

	req := testutil.AuthenticatedRequest(t,
		http.MethodDelete,
		fmt.Sprintf("/api/approval-queue/%d", item.ID),
		nil,
	)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify item was deleted
	var count int64
	database.Model(&db.ApprovalQueueItem{}).Where("id = ?", item.ID).Count(&count)
	if count != 0 {
		t.Errorf("Expected item to be deleted, but it still exists")
	}
}

func TestDismissQueueItem_Approved(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	ic := db.IntegrationConfig{
		Type: "sonarr", Name: "Test", URL: "http://localhost:8989", APIKey: "key",
	}
	database.Create(&ic)

	item := db.ApprovalQueueItem{
		MediaName: "Firefly", MediaType: "show",
		SizeBytes: 5000000, IntegrationID: ic.ID, ExternalID: "1", Status: db.StatusApproved,
	}
	database.Create(&item)

	req := testutil.AuthenticatedRequest(t,
		http.MethodDelete,
		fmt.Sprintf("/api/approval-queue/%d", item.ID),
		nil,
	)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("Expected 400 for approved item, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestDismissQueueItem_NotFound(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	req := testutil.AuthenticatedRequest(t,
		http.MethodDelete,
		"/api/approval-queue/99999",
		nil,
	)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("Expected 404, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestClearQueue(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	ic := db.IntegrationConfig{
		Type: "sonarr", Name: "Test", URL: "http://localhost:8989", APIKey: "key",
	}
	database.Create(&ic)

	// Create 2 pending + 1 rejected items
	database.Create(&db.ApprovalQueueItem{
		MediaName: "Firefly", MediaType: "show",
		SizeBytes: 1000, IntegrationID: ic.ID, ExternalID: "1", Status: db.StatusPending,
	})
	database.Create(&db.ApprovalQueueItem{
		MediaName: "Serenity", MediaType: "movie",
		SizeBytes: 2000, IntegrationID: ic.ID, ExternalID: "2", Status: db.StatusPending,
	})
	snoozed := time.Now().Add(24 * time.Hour)
	database.Create(&db.ApprovalQueueItem{
		MediaName: "Firefly - Season 1", MediaType: "season",
		SizeBytes: 3000, IntegrationID: ic.ID, ExternalID: "3",
		Status: db.StatusRejected, SnoozedUntil: &snoozed,
	})

	req := testutil.AuthenticatedRequest(t, http.MethodPost, "/api/approval-queue/clear", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var result map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}
	cleared, ok := result["cleared"].(float64)
	if !ok || int(cleared) != 3 {
		t.Errorf("Expected cleared=3, got %v", result["cleared"])
	}

	// Verify queue is empty
	var remaining int64
	database.Model(&db.ApprovalQueueItem{}).Count(&remaining)
	if remaining != 0 {
		t.Errorf("Expected 0 remaining items, got %d", remaining)
	}
}

func TestManualDelete_ApprovalMode(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	// Set approval mode
	database.Model(&db.PreferenceSet{}).Where("id = 1").Updates(map[string]any{
		"default_disk_group_mode": db.ModeApproval,
		"deletions_enabled":       true,
	})

	ic := db.IntegrationConfig{
		Type: "sonarr", Name: "Test", URL: "http://localhost:8989", APIKey: "key",
	}
	database.Create(&ic)

	body := fmt.Sprintf(`[{"mediaName":"Firefly","mediaType":"show","integrationId":%d,"externalId":"1","sizeBytes":5000000,"score":0.85}]`, ic.ID)
	req := testutil.AuthenticatedRequest(t, http.MethodPost, "/api/delete", strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200 in approval mode, got %d: %s", rec.Code, rec.Body.String())
	}

	var result map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}
	if queued, ok := result["queued"].(float64); !ok || int(queued) != 1 {
		t.Errorf("Expected queued=1, got %v", result["queued"])
	}
	if mode, ok := result["mode"].(string); !ok || mode != db.ModeApproval {
		t.Errorf("Expected mode='approval', got %v", result["mode"])
	}

	// Verify item was created as pending+user_initiated in approval queue
	var item db.ApprovalQueueItem
	if err := database.Where("media_name = ? AND media_type = ?", "Firefly", "show").First(&item).Error; err != nil {
		t.Fatalf("Expected approval queue item to exist: %v", err)
	}
	if item.Status != db.StatusPending {
		t.Errorf("Expected status=%q, got %q", db.StatusPending, item.Status)
	}
	if !item.UserInitiated {
		t.Error("Expected UserInitiated=true for manually queued item")
	}
}

func TestManualDelete_DryRunMode(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	// Set dry-run mode with deletions enabled
	database.Model(&db.PreferenceSet{}).Where("id = 1").Updates(map[string]any{
		"default_disk_group_mode": db.ModeDryRun,
		"deletions_enabled":       true,
	})

	ic := db.IntegrationConfig{
		Type: "sonarr", Name: "Test", URL: "http://localhost:8989", APIKey: "key",
	}
	database.Create(&ic)

	body := fmt.Sprintf(`[{"mediaName":"Firefly","mediaType":"show","integrationId":%d,"externalId":"1","sizeBytes":5000000,"score":0.85}]`, ic.ID)
	req := testutil.AuthenticatedRequest(t, http.MethodPost, "/api/delete", strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200 in dry-run mode, got %d: %s", rec.Code, rec.Body.String())
	}

	var result map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}
	if queued, ok := result["queued"].(float64); !ok || int(queued) != 1 {
		t.Errorf("Expected queued=1, got %v", result["queued"])
	}
	if mode, ok := result["mode"].(string); !ok || mode != db.ModeDryRun {
		t.Errorf("Expected mode='dry-run', got %v", result["mode"])
	}
}

func TestManualDelete_DeletionsDisabled(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	// Disable deletions in auto mode — should still accept (dry-run internally)
	database.Model(&db.PreferenceSet{}).Where("id = 1").Updates(map[string]any{
		"default_disk_group_mode": db.ModeAuto,
		"deletions_enabled":       false,
	})

	ic := db.IntegrationConfig{
		Type: "radarr", Name: "Test", URL: "http://localhost:7878", APIKey: "key",
	}
	database.Create(&ic)

	body := fmt.Sprintf(`[{"mediaName":"Serenity","mediaType":"movie","integrationId":%d,"externalId":"42","sizeBytes":3000000,"score":0.72}]`, ic.ID)
	req := testutil.AuthenticatedRequest(t, http.MethodPost, "/api/delete", strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200 when deletions disabled, got %d: %s", rec.Code, rec.Body.String())
	}

	var result map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}
	if queued, ok := result["queued"].(float64); !ok || int(queued) != 1 {
		t.Errorf("Expected queued=1, got %v", result["queued"])
	}
}

func TestManualDelete_ResolvesPerDiskGroupMode(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	// Set global preference to dry-run — but the disk group linked to the
	// integration is set to approval mode. ManualDelete should use the
	// per-disk-group mode (approval), not the global preference (dry-run).
	database.Model(&db.PreferenceSet{}).Where("id = 1").Updates(map[string]any{
		"default_disk_group_mode": db.ModeDryRun,
		"deletions_enabled":       true,
	})

	// Create integration
	ic := db.IntegrationConfig{
		Type: "sonarr", Name: "Test", URL: "http://localhost:8989", APIKey: "key",
	}
	database.Create(&ic)

	// Create disk group and set its mode to approval (via raw SQL to avoid GORM default-field trap)
	database.Exec("INSERT INTO disk_groups (mount_path, total_bytes, used_bytes, mode, threshold_pct, target_pct) VALUES (?, ?, ?, ?, ?, ?)",
		"/mnt/media", 1000000, 500000, db.ModeApproval, 85, 75)

	// Link integration to disk group via junction table
	database.Create(&db.DiskGroupIntegration{DiskGroupID: 1, IntegrationID: ic.ID})

	body := fmt.Sprintf(`[{"mediaName":"Firefly","mediaType":"show","integrationId":%d,"externalId":"1","sizeBytes":5000000,"score":0.85}]`, ic.ID)
	req := testutil.AuthenticatedRequest(t, http.MethodPost, "/api/delete", strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var result map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	// ManualDelete should resolve mode from disk group (approval), not preference (dry-run).
	// In approval mode, the item is queued to the approval queue, not the deletion queue.
	if mode, ok := result["mode"].(string); !ok || mode != db.ModeApproval {
		t.Errorf("Expected mode='approval' (from disk group), got %v", result["mode"])
	}
	if queued, ok := result["queued"].(float64); !ok || int(queued) != 1 {
		t.Errorf("Expected queued=1, got %v", result["queued"])
	}

	// Verify item landed in approval queue (not deletion queue)
	var item db.ApprovalQueueItem
	if err := database.Where("media_name = ? AND media_type = ?", "Firefly", "show").First(&item).Error; err != nil {
		t.Fatalf("Expected approval queue item to exist: %v", err)
	}
	if item.Status != db.StatusPending {
		t.Errorf("Expected status=%q, got %q", db.StatusPending, item.Status)
	}
}

// The integration is on an auto group and an approval group. The item's path in
// the library decides, and an unknown item is not deleted under a guess.
func TestManualDelete_ResolvesDiskGroupFromPath(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e, reg := testutil.SetupTestServerWithRegistry(t, database)
	ic := db.IntegrationConfig{Type: "sonarr", Name: "Test", URL: "http://localhost:8989", APIKey: "key"}
	database.Create(&ic)
	autoGroup := db.DiskGroup{MountPath: "/mnt/auto", Mode: db.ModeAuto}
	approvalGroup := db.DiskGroup{MountPath: "/mnt/approval", Mode: db.ModeApproval}
	for _, g := range []*db.DiskGroup{&autoGroup, &approvalGroup} {
		database.Create(g)
		database.Create(&db.DiskGroupIntegration{DiskGroupID: g.ID, IntegrationID: ic.ID})
	}

	reg.Preview.SetPreviewCache([]integrations.MediaItem{
		{Title: "Firefly", Type: "show", IntegrationID: ic.ID, ExternalID: "1", Path: "/mnt/approval/Firefly"},
	}, db.PreferenceSet{}, nil, nil, &engine.EvaluationContext{})

	body := fmt.Sprintf(`[
		{"mediaName":"Firefly","mediaType":"show","integrationId":%[1]d,"externalId":"1"},
		{"mediaName":"Firefly","mediaType":"show","integrationId":%[1]d,"externalId":"2"}
	]`, ic.ID)
	req := testutil.AuthenticatedRequest(t, http.MethodPost, "/api/delete", strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var result services.ManualDeleteResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}
	if result.Mode != db.ModeApproval || result.Queued != 1 || result.Failed != 1 {
		t.Errorf("got %+v, want mode approval with 1 queued and 1 failed", result)
	}
	if reg.Deletion.QueueLen() != 0 {
		t.Error("an item was queued for live deletion")
	}
	var holds []db.ApprovalQueueItem
	database.Find(&holds)
	if len(holds) != 1 || holds[0].DiskGroupID == nil || *holds[0].DiskGroupID != approvalGroup.ID {
		t.Errorf("holds = %+v, want one on the approval group", holds)
	}
}

func TestManualDelete_FallsBackToPreferenceWhenNoLink(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	// Set global preference to approval — with no disk group link, ManualDelete
	// should fall back to the preference.
	database.Model(&db.PreferenceSet{}).Where("id = 1").Updates(map[string]any{
		"default_disk_group_mode": db.ModeApproval,
		"deletions_enabled":       true,
	})

	// Create integration but do NOT link it to any disk group
	ic := db.IntegrationConfig{
		Type: "radarr", Name: "Test", URL: "http://localhost:7878", APIKey: "key",
	}
	database.Create(&ic)

	body := fmt.Sprintf(`[{"mediaName":"Serenity","mediaType":"movie","integrationId":%d,"externalId":"42","sizeBytes":3000000,"score":0.72}]`, ic.ID)
	req := testutil.AuthenticatedRequest(t, http.MethodPost, "/api/delete", strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var result map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	// Should fall back to preference mode (approval) since no disk group link exists
	if mode, ok := result["mode"].(string); !ok || mode != db.ModeApproval {
		t.Errorf("Expected mode='approval' (from preference fallback), got %v", result["mode"])
	}
}

func TestApproveQueueItem_DryRunMode(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	// Set dry-run mode — approval should still succeed (simulated deletion)
	database.Model(&db.PreferenceSet{}).Where("id = 1").Updates(map[string]any{
		"default_disk_group_mode": db.ModeDryRun,
		"deletions_enabled":       true,
	})

	ic := db.IntegrationConfig{
		Type: "sonarr", Name: "Test", URL: "http://localhost:8989", APIKey: "key",
	}
	database.Create(&ic)

	item := db.ApprovalQueueItem{
		MediaName: "Firefly", MediaType: "show",
		SizeBytes: 5000000, IntegrationID: ic.ID, ExternalID: "1", Status: db.StatusPending,
		UserInitiated: true, // only a manual delete can have no disk group
	}
	database.Create(&item)

	req := testutil.AuthenticatedRequest(t,
		http.MethodPost,
		fmt.Sprintf("/api/approval-queue/%d/approve", item.ID),
		nil,
	)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200 in dry-run mode, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify status changed to approved
	var approved db.ApprovalQueueItem
	database.First(&approved, item.ID)
	if approved.Status != db.StatusApproved {
		t.Errorf("Expected status %q, got %q", db.StatusApproved, approved.Status)
	}
}

func TestListApprovalQueue_RequiresAuth(t *testing.T) {
	database := testutil.SetupTestDB(t)
	e := testutil.SetupTestServer(t, database)

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/api/approval-queue", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("Expected 401 without auth, got %d", rec.Code)
	}
}
