package services

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"gorm.io/gorm"

	"capacitarr/internal/db"
)

func TestAuditLogService_Create(t *testing.T) {
	database := setupTestDB(t)
	svc := NewAuditLogService(database)

	entry := db.AuditLogEntry{
		MediaName: "Firefly",
		MediaType: "show",
		Action:    db.ActionDeleted,
		SizeBytes: 5069636198,
		Score:     0.85,
	}

	if err := svc.Create(entry); err != nil {
		t.Fatalf("Create returned error: %v", err)
	}

	var count int64
	database.Model(&db.AuditLogEntry{}).Count(&count)
	if count != 1 {
		t.Errorf("expected 1 entry, got %d", count)
	}

	var saved db.AuditLogEntry
	database.First(&saved)
	if saved.MediaName != "Firefly" {
		t.Errorf("expected media name 'Firefly', got %q", saved.MediaName)
	}
	if saved.Action != db.ActionDeleted {
		t.Errorf("expected action %q, got %q", db.ActionDeleted, saved.Action)
	}
	if saved.Score != 0.85 {
		t.Errorf("expected score 0.85, got %f", saved.Score)
	}
}

func TestAuditLogService_PruneOlderThan(t *testing.T) {
	database := setupTestDB(t)
	svc := NewAuditLogService(database)

	// Create entries: one old, one recent
	now := time.Now().UTC()
	old := db.AuditLogEntry{
		MediaName: "Serenity", MediaType: "movie",
		Action: db.ActionDeleted, SizeBytes: 1000,
		CreatedAt: now.AddDate(0, 0, -60),
	}
	recent := db.AuditLogEntry{
		MediaName: "Serenity 2", MediaType: "movie",
		Action: db.ActionDeleted, SizeBytes: 2000,
		CreatedAt: now.AddDate(0, 0, -5),
	}

	database.Create(&old)
	database.Create(&recent)

	pruned, err := svc.PruneOlderThan(30)
	if err != nil {
		t.Fatalf("PruneOlderThan returned error: %v", err)
	}
	if pruned != 1 {
		t.Errorf("expected 1 entry pruned, got %d", pruned)
	}

	// Recent entry should remain
	var remaining []db.AuditLogEntry
	database.Find(&remaining)
	if len(remaining) != 1 {
		t.Fatalf("expected 1 remaining entry, got %d", len(remaining))
	}
	if remaining[0].MediaName != "Serenity 2" {
		t.Errorf("expected recent movie to remain, got %q", remaining[0].MediaName)
	}
}

func TestAuditLogService_ListRecent(t *testing.T) {
	database := setupTestDB(t)
	svc := NewAuditLogService(database)

	// Create 3 entries
	for i := 0; i < 3; i++ {
		_ = svc.Create(db.AuditLogEntry{
			MediaName: "Firefly", MediaType: "show",
			Action: db.ActionDeleted, SizeBytes: 1000,
		})
	}

	logs, err := svc.ListRecent(2)
	if err != nil {
		t.Fatalf("ListRecent returned error: %v", err)
	}
	if len(logs) != 2 {
		t.Errorf("expected 2 entries, got %d", len(logs))
	}
}

func TestAuditLogService_ListGrouped(t *testing.T) {
	database := setupTestDB(t)
	svc := NewAuditLogService(database)

	// Create a show season entry and a movie
	_ = svc.Create(db.AuditLogEntry{
		MediaName: "Firefly - Season 1", MediaType: "season",
		Action: db.ActionDeleted, SizeBytes: 5000,
	})
	_ = svc.Create(db.AuditLogEntry{
		MediaName: "Serenity", MediaType: "movie",
		Action: db.ActionDeleted, SizeBytes: 3000,
	})

	result, err := svc.ListGrouped(100)
	if err != nil {
		t.Fatalf("ListGrouped returned error: %v", err)
	}
	if len(result) != 2 {
		t.Errorf("expected 2 results (1 group + 1 single), got %d", len(result))
	}

	// First should be the group
	foundGroup := false
	foundSingle := false
	for _, r := range result {
		if r.Type == "group" && r.Group != nil && r.Group.ShowTitle == "Firefly" {
			foundGroup = true
		}
		if r.Type == "single" && r.Entry != nil && r.Entry.MediaName == "Serenity" {
			foundSingle = true
		}
	}
	if !foundGroup {
		t.Error("expected a group for 'Firefly'")
	}
	if !foundSingle {
		t.Error("expected a single entry for 'Serenity'")
	}
}

func TestAuditLogService_ListPaginated(t *testing.T) {
	database := setupTestDB(t)
	svc := NewAuditLogService(database)

	// Create entries
	for i := 0; i < 5; i++ {
		_ = svc.Create(db.AuditLogEntry{
			MediaName: "Firefly", MediaType: "show",
			Action: db.ActionDeleted, SizeBytes: 1000,
		})
	}

	result, err := svc.ListPaginated(AuditListParams{
		Limit: 3, Offset: 0, SortBy: "created_at", SortDir: "desc",
	})
	if err != nil {
		t.Fatalf("ListPaginated returned error: %v", err)
	}
	if result.Total != 5 {
		t.Errorf("expected total 5, got %d", result.Total)
	}
	if len(result.Data) != 3 {
		t.Errorf("expected 3 entries in data, got %d", len(result.Data))
	}
}

func TestAuditLogService_ListPaginated_Search(t *testing.T) {
	database := setupTestDB(t)
	svc := NewAuditLogService(database)

	_ = svc.Create(db.AuditLogEntry{MediaName: "Firefly", MediaType: "show", Action: db.ActionDeleted})
	_ = svc.Create(db.AuditLogEntry{MediaName: "Serenity", MediaType: "movie", Action: db.ActionDeleted})

	result, err := svc.ListPaginated(AuditListParams{
		Limit: 10, Search: "Serenity",
	})
	if err != nil {
		t.Fatalf("ListPaginated returned error: %v", err)
	}
	if result.Total != 1 {
		t.Errorf("expected total 1 for search, got %d", result.Total)
	}
}

func TestAuditLogService_PruneOlderThan_ZeroKeepsForever(t *testing.T) {
	database := setupTestDB(t)
	svc := NewAuditLogService(database)

	// Create an old entry
	old := db.AuditLogEntry{
		MediaName: "Serenity", MediaType: "movie",
		Action: db.ActionDeleted, SizeBytes: 1000,
		CreatedAt: time.Now().UTC().AddDate(-1, 0, 0),
	}
	database.Create(&old)

	pruned, err := svc.PruneOlderThan(0)
	if err != nil {
		t.Fatalf("PruneOlderThan(0) returned error: %v", err)
	}
	if pruned != 0 {
		t.Errorf("expected 0 entries pruned with retention=0, got %d", pruned)
	}
}

// The log keeps the time of both steps, so an entry is never changed.
func TestAuditLogService_ResultIsASecondEntry(t *testing.T) {
	database := setupTestDB(t)
	svc := NewAuditLogService(database)
	for _, tt := range []struct {
		log  func(uint) error
		want string
	}{{svc.LogDeleted, db.ActionDeleted}, {svc.LogFailed, db.ActionFailed}} {
		t.Run(tt.want, func(t *testing.T) {
			integration := seedTestIntegration(t, database)
			sentID, err := svc.LogSent(db.AuditLogEntry{
				MediaName: "Serenity", MediaType: "movie", SizeBytes: 1000, Score: 0.9, Trigger: db.TriggerUser, IntegrationID: integration, ExternalID: "4",
			})
			if err != nil {
				t.Fatal(err)
			}
			var before db.AuditLogEntry
			if err := database.First(&before, sentID).Error; err != nil || before.Action != db.ActionPendingDelete {
				t.Fatalf("sent entry = %+v, %v", before, err)
			}
			// An integration can be removed while its app is still deleting.
			if err := database.Delete(&db.IntegrationConfig{}, *integration).Error; err != nil {
				t.Fatal(err)
			}
			time.Sleep(2 * time.Millisecond)
			if err := tt.log(sentID); err != nil {
				t.Fatal(err)
			}

			var entries []db.AuditLogEntry
			if err := database.Where("id >= ?", sentID).Order("id").Find(&entries).Error; err != nil || len(entries) != 2 {
				t.Fatalf("got %d entries, %v; want 2", len(entries), err)
			}
			sent, result := entries[0], entries[1]
			if sent.Action != db.ActionPendingDelete || !sent.CreatedAt.Equal(before.CreatedAt) {
				t.Errorf("the sent entry changed to %+v", sent)
			}
			if result.Action != tt.want || !result.CreatedAt.After(sent.CreatedAt) || result.MediaName != "Serenity" || result.SizeBytes != 1000 || result.Trigger != db.TriggerUser {
				t.Errorf("result = %+v", result)
			}
		})
	}
	if err := svc.LogDeleted(999); err == nil {
		t.Error("logged a result without a sent entry")
	}
}

func TestAuditLogService_GroupedSizeCountsADeletionOnce(t *testing.T) {
	svc := NewAuditLogService(setupTestDB(t))
	id, err := svc.LogSent(db.AuditLogEntry{MediaName: "Firefly - Season 1", MediaType: "season", SizeBytes: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.LogDeleted(id); err != nil {
		t.Fatal(err)
	}
	groups, err := svc.ListGrouped(10)
	if err != nil || len(groups) != 1 || groups[0].Group == nil {
		t.Fatalf("groups = %+v, %v", groups, err)
	}
	if g := groups[0].Group; g.TotalSize != 1000 || len(g.Children) != 2 {
		t.Errorf("total size = %d with %d entries, want 1000 with 2", g.TotalSize, len(g.Children))
	}
}

// seedApps creates two Sonarr apps, because the audit log refers to them.
func seedApps(t *testing.T, database *gorm.DB) (sonarr, sonarr4K uint) {
	t.Helper()
	apps := []db.IntegrationConfig{
		{Type: "sonarr", Name: "Sonarr", URL: "http://sonarr:8989", APIKey: "key"},
		{Type: "sonarr", Name: "Sonarr 4K", URL: "http://sonarr-4k:8989", APIKey: "key"},
	}
	if err := database.Create(&apps).Error; err != nil {
		t.Fatalf("seed apps: %v", err)
	}
	return apps[0].ID, apps[1].ID
}

// Titles are not unique, so only the app and the ID tell which show an entry is about.
func TestAuditLogService_ListGroupedKeepsShowsApart(t *testing.T) {
	database := setupTestDB(t)
	svc := NewAuditLogService(database)
	sonarr, sonarr4K := seedApps(t, database)

	for _, e := range []struct {
		app    *uint
		id     string
		season int
		size   int64
	}{
		{&sonarr, "12-s1", 1, 1},
		{&sonarr, "13-s1", 1, 10},
		{&sonarr4K, "12-s1", 1, 100},
		{nil, "", 1, 1000}, // from before entries had an ID
		{nil, "", 2, 1000},
		{&sonarr, "12-s2", 2, 1},
		{nil, "12-s1", 1, 1000}, // its app was removed
	} {
		if err := svc.Create(db.AuditLogEntry{
			MediaName: fmt.Sprintf("Firefly - Season %d", e.season), MediaType: "season", Action: db.ActionDeleted,
			IntegrationID: e.app, ExternalID: e.id, SizeBytes: e.size,
		}); err != nil {
			t.Fatal(err)
		}
	}

	groups, err := svc.ListGrouped(100)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(groups))
	for _, g := range groups {
		if g.Group == nil || g.Group.ShowTitle != "Firefly" {
			t.Fatalf("not a group of Firefly: %+v", g)
		}
		got = append(got, fmt.Sprintf("%d entries, %d bytes", len(g.Group.Children), g.Group.TotalSize))
	}
	slices.Sort(got)
	want := []string{"1 entries, 10 bytes", "1 entries, 100 bytes", "2 entries, 2 bytes", "3 entries, 3000 bytes"}
	if !slices.Equal(got, want) {
		t.Errorf("groups = %q, want %q", got, want)
	}
}

// An app can be removed while its items are queued for deletion. The database refuses
// an entry that refers to a missing app, but what happened must still be recorded.
func TestAuditLogService_KeepsEntriesOfRemovedApps(t *testing.T) {
	entry := func(app uint) db.AuditLogEntry {
		return db.AuditLogEntry{
			MediaName: "Serenity", MediaType: "movie", Action: db.ActionCancelled, IntegrationID: &app, ExternalID: "7",
		}
	}
	tests := []struct {
		name string
		log  func(*AuditLogService, uint) error
	}{
		{"entry", func(s *AuditLogService, app uint) error { return s.Create(entry(app)) }},
		{"sent for deletion", func(s *AuditLogService, app uint) error {
			_, err := s.LogSent(entry(app))
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			database := setupTestDB(t)
			svc := NewAuditLogService(database)
			app, _ := seedApps(t, database)
			if err := database.Delete(&db.IntegrationConfig{}, app).Error; err != nil {
				t.Fatal(err)
			}

			if err := tt.log(svc, app); err != nil {
				t.Fatalf("entry was not saved: %v", err)
			}
			logs, err := svc.ListRecent(10)
			if err != nil || len(logs) != 1 {
				t.Fatalf("logs = %+v, %v", logs, err)
			}
			if logs[0].IntegrationID != nil || logs[0].ExternalID != "7" {
				t.Errorf("entry has app %v and ID %q, want no app and ID 7", logs[0].IntegrationID, logs[0].ExternalID)
			}
		})
	}
}
