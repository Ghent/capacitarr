package db

import (
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigrations_UpDown(t *testing.T) {
	// Use the shared helper from driver_test.go
	gormDB := openTestDB(t)
	sqlDB, err := gormDB.DB()
	if err != nil {
		t.Fatalf("Failed to get sql.DB: %v", err)
	}

	// Run all migrations up
	if err := RunMigrations(sqlDB); err != nil {
		t.Fatalf("Migrations UP failed: %v", err)
	}

	// Run all migrations down to version 0
	if err := RunMigrationsDown(sqlDB); err != nil {
		t.Fatalf("Migrations DOWN failed: %v", err)
	}

	// Run all migrations up again (should be clean)
	if err := RunMigrations(sqlDB); err != nil {
		t.Fatalf("Second migrations UP failed: %v", err)
	}
}

func TestMigrations_Idempotent(t *testing.T) {
	gormDB := openTestDB(t)
	sqlDB, err := gormDB.DB()
	if err != nil {
		t.Fatalf("Failed to get sql.DB: %v", err)
	}

	// Run migrations up twice — second run should be a no-op
	if err := RunMigrations(sqlDB); err != nil {
		t.Fatalf("First migrations UP failed: %v", err)
	}
	if err := RunMigrations(sqlDB); err != nil {
		t.Fatalf("Second migrations UP (idempotent) failed: %v", err)
	}
}

// Snoozes made from the deletion queue were saved without an external ID. The
// upgrade must keep them working, without guessing between items with one title.
func TestMigration_BackfillsSnoozeExternalID(t *testing.T) {
	const preview = `{"items":[
		{"item":{"title":"Serenity","type":"movie","integrationId":1,"externalId":"42"}},
		{"item":{"title":"Serenity","type":"movie","integrationId":2,"externalId":"7"}},
		{"item":{"title":"Firefly","type":"show","integrationId":1,"externalId":"1"}},
		{"item":{"title":"Firefly","type":"show","integrationId":1,"externalId":"2"}}
	]}`
	for name, tt := range map[string]struct {
		preview string
		want    map[string]string
	}{
		"saved library":         {preview, map[string]string{"Serenity": "42", "Firefly": "", "Kept": "9"}},
		"unreadable library":    {"not json", map[string]string{"Serenity": "", "Firefly": "", "Kept": "9"}},
		"library with no items": {`{"items":null}`, map[string]string{"Serenity": "", "Firefly": "", "Kept": "9"}},
	} {
		t.Run(name, func(t *testing.T) {
			gormDB := openTestDB(t)
			sqlDB, err := gormDB.DB()
			if err != nil {
				t.Fatalf("Failed to get sql.DB: %v", err)
			}
			goose.SetBaseFS(embedMigrations)
			if err := goose.SetDialect("sqlite3"); err != nil {
				t.Fatalf("set dialect: %v", err)
			}
			if err := goose.UpTo(sqlDB, "migrations", 22); err != nil {
				t.Fatalf("migrate to 22: %v", err)
			}
			for _, stmt := range []string{
				`INSERT INTO integration_configs (id, type, name, url, api_key) VALUES (1, 'radarr', 'Test', 'http://localhost', 'key')`,
				`INSERT INTO approval_queue (media_name, media_type, integration_id, external_id, status) VALUES
					('Serenity', 'movie', 1, '', 'rejected'), ('Firefly', 'show', 1, '', 'rejected'), ('Kept', 'movie', 1, '9', 'rejected')`,
			} {
				if err := gormDB.Exec(stmt).Error; err != nil {
					t.Fatalf("seed: %v", err)
				}
			}
			if err := gormDB.Exec(`INSERT INTO media_cache (id, preview_json) VALUES (1, ?)`, tt.preview).Error; err != nil {
				t.Fatalf("seed preview: %v", err)
			}

			if err := RunMigrations(sqlDB); err != nil {
				t.Fatalf("migrate up: %v", err)
			}
			var rows []ApprovalQueueItem
			gormDB.Find(&rows)
			if len(rows) != len(tt.want) {
				t.Fatalf("got %d rows, want %d", len(rows), len(tt.want))
			}
			for _, row := range rows {
				if row.ExternalID != tt.want[row.MediaName] {
					t.Errorf("%s external ID = %q, want %q", row.MediaName, row.ExternalID, tt.want[row.MediaName])
				}
			}
		})
	}
}
