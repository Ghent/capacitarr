package db

import (
	"reflect"
	"testing"
	"time"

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

// The global mode of a 2.x database must not become the default for new disk
// groups, or they could start deleting right after the upgrade.
func TestMigration_RenamesExecutionMode(t *testing.T) {
	for name, tt := range map[string]struct {
		from  int64
		setup []string
		want  string
	}{
		"2.x database is renamed and reset": {5, []string{
			`INSERT INTO preference_sets (id, execution_mode, poll_interval_seconds) VALUES (1, 'auto', 600)`,
		}, ModeDryRun},
		"database renamed by an earlier release keeps its mode": {24, []string{
			`ALTER TABLE preference_sets RENAME COLUMN execution_mode TO default_disk_group_mode`,
			`INSERT INTO preference_sets (id, default_disk_group_mode, poll_interval_seconds) VALUES (1, 'auto', 600)`,
		}, ModeAuto},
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
			if err := goose.UpTo(sqlDB, "migrations", tt.from); err != nil {
				t.Fatalf("migrate to %d: %v", tt.from, err)
			}
			for _, stmt := range tt.setup {
				if err := gormDB.Exec(stmt).Error; err != nil {
					t.Fatalf("setup: %v", err)
				}
			}

			if err := RunMigrations(sqlDB); err != nil {
				t.Fatalf("migrate up: %v", err)
			}
			pref, err := seedDefaultPreferences(gormDB)
			if err != nil {
				t.Fatalf("load preferences: %v", err)
			}
			if pref.DefaultDiskGroupMode != tt.want {
				t.Errorf("default mode = %q, want %q", pref.DefaultDiskGroupMode, tt.want)
			}
			if pref.PollIntervalSeconds != 600 {
				t.Errorf("poll interval = %d, want 600", pref.PollIntervalSeconds)
			}
		})
	}
}

// Items stuck by a failed or cancelled deletion get a full countdown again,
// because the owner may have chosen to keep them. Other items are not touched.
func TestMigration_ReleasesStuckSunsetItems(t *testing.T) {
	gormDB := openTestDB(t)
	sqlDB, err := gormDB.DB()
	if err != nil {
		t.Fatalf("Failed to get sql.DB: %v", err)
	}
	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatalf("set dialect: %v", err)
	}
	if err := goose.UpTo(sqlDB, "migrations", 23); err != nil {
		t.Fatalf("migrate to 23: %v", err)
	}
	// The model has columns that this version does not have yet.
	if err := gormDB.Exec("INSERT INTO disk_groups (id, mount_path, total_bytes, used_bytes) VALUES (1, '/mnt/media', 0, 0)").Error; err != nil {
		t.Fatalf("seed disk group: %v", err)
	}
	past := time.Now().UTC().AddDate(0, 0, -3)
	for _, row := range []any{
		&IntegrationConfig{ID: 1, Type: "radarr", Name: "Test", URL: "http://localhost", APIKey: "key"},
		&SunsetQueueItem{MediaName: "Serenity", MediaType: "movie", IntegrationID: 1, ExternalID: "1", DiskGroupID: 1,
			DeletionDate: past, ExpiredAt: &past, Status: SunsetStatusExpired},
		&SunsetQueueItem{MediaName: "Firefly", MediaType: "show", IntegrationID: 1, ExternalID: "2", DiskGroupID: 1,
			DeletionDate: past, Status: SunsetStatusPending},
	} {
		if err := gormDB.Save(row).Error; err != nil {
			t.Fatalf("seed %T: %v", row, err)
		}
	}
	if err := gormDB.Exec("INSERT OR REPLACE INTO preference_sets (id, sunset_days) VALUES (1, 14)").Error; err != nil {
		t.Fatalf("seed preferences: %v", err)
	}

	if err := RunMigrations(sqlDB); err != nil {
		t.Fatalf("migrate up: %v", err)
	}

	var rows []SunsetQueueItem
	if err := gormDB.Order("external_id").Find(&rows).Error; err != nil || len(rows) != 2 {
		t.Fatalf("got %d rows, err %v", len(rows), err)
	}
	if rows[0].ExpiredAt != nil || rows[0].Status != SunsetStatusPending {
		t.Errorf("stuck item still claimed: %+v", rows[0])
	}
	want := time.Now().UTC().AddDate(0, 0, 14)
	if diff := rows[0].DeletionDate.Sub(want).Abs(); diff > time.Minute {
		t.Errorf("deletion date = %v, want about %v", rows[0].DeletionDate, want)
	}
	if !rows[1].DeletionDate.Equal(past) {
		t.Errorf("untouched item moved to %v", rows[1].DeletionDate)
	}
	// The sunset scan compares dates in SQL, so the stored format must match.
	var due []SunsetQueueItem
	gormDB.Where("deletion_date <= ?", time.Now().UTC().AddDate(0, 0, 13)).Find(&due)
	if len(due) != 1 || due[0].MediaName != "Firefly" {
		t.Errorf("due before the countdown ends: %v, want only Firefly", due)
	}
	gormDB.Where("deletion_date <= ?", time.Now().UTC().AddDate(0, 0, 15)).Find(&due)
	if len(due) != 2 {
		t.Errorf("%d items due after the countdown, want 2", len(due))
	}
	var formats []string
	gormDB.Raw("SELECT DISTINCT substr(CAST(deletion_date AS TEXT), 11, 1) FROM sunset_queue").Scan(&formats)
	if len(formats) != 1 {
		t.Errorf("deletion dates are stored in different formats: %q", formats)
	}
}

// Upgrading must not split or change a disk group. Going back keeps one per path.
func TestMigration_DiskNumbers(t *testing.T) {
	gormDB := openTestDB(t)
	sqlDB, err := gormDB.DB()
	if err != nil {
		t.Fatalf("Failed to get sql.DB: %v", err)
	}
	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatalf("set dialect: %v", err)
	}
	if err := goose.UpTo(sqlDB, "migrations", 25); err != nil {
		t.Fatalf("migrate to 25: %v", err)
	}
	if err := gormDB.Exec("INSERT INTO disk_groups (id, mount_path, total_bytes, used_bytes, threshold_pct, target_pct, mode) VALUES (7, '/media', 1000, 900, 80, 70, 'auto')").Error; err != nil {
		t.Fatalf("seed disk group: %v", err)
	}

	if err := RunMigrations(sqlDB); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	var groups []DiskGroup
	if err := gormDB.Find(&groups).Error; err != nil || len(groups) != 1 {
		t.Fatalf("got %d disk groups, err %v", len(groups), err)
	}
	if g := groups[0]; g.ID != 7 || g.DiskNumber != 1 || g.Mode != ModeAuto || g.ThresholdPct != 80 || g.TargetPct != 70 || g.AwaitingDiskChoice {
		t.Errorf("disk group changed: %+v", g)
	}

	if err := gormDB.Create(&DiskGroup{MountPath: "/media"}).Error; err == nil {
		t.Error("a second disk 1 was accepted at the same path")
	}
	if err := gormDB.Create(&DiskGroup{MountPath: "/media", DiskNumber: 2}).Error; err != nil {
		t.Errorf("disk 2 was refused: %v", err)
	}

	if err := goose.DownTo(sqlDB, "migrations", 25); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	var ids []uint
	if err := gormDB.Raw("SELECT id FROM disk_groups").Scan(&ids).Error; err != nil || len(ids) != 1 || ids[0] != 7 {
		t.Errorf("disk groups after going back = %v (error %v), want only 7", ids, err)
	}
}

// The audit log must keep every entry when a new action is allowed.
func TestMigration_AllowsFailedAuditEntries(t *testing.T) {
	gormDB := openTestDB(t)
	sqlDB, err := gormDB.DB()
	if err != nil {
		t.Fatal(err)
	}
	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(sqlDB, "migrations", 27); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{ActionDeleted, ActionDryDelete, ActionCancelled, ActionPendingDelete} {
		if err := gormDB.Create(&AuditLogEntry{
			MediaName: "Serenity", MediaType: "movie", ScoreDetails: "[]", Action: action, SizeBytes: 1000, Score: 0.5,
			Trigger: TriggerUser, DryRunReason: DryRunReasonExecutionMode, ExternalID: "4", CollectionGroup: "Serenity Collection", CreatedAt: time.Now().UTC(),
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	load := func() (entries []AuditLogEntry) {
		t.Helper()
		if err := gormDB.Order("id").Find(&entries).Error; err != nil {
			t.Fatal(err)
		}
		return entries
	}
	before := load()

	if err := goose.UpTo(sqlDB, "migrations", 28); err != nil {
		t.Fatal(err)
	}
	if after := load(); !reflect.DeepEqual(after, before) {
		t.Errorf("entries changed from %+v to %+v", before, after)
	}
	if err := gormDB.Create(&AuditLogEntry{MediaName: "Firefly", MediaType: "show", Action: ActionFailed}).Error; err != nil {
		t.Errorf("a failed entry is rejected: %v", err)
	}

	if err := goose.DownTo(sqlDB, "migrations", 27); err != nil {
		t.Fatal(err)
	}
	if after := load(); len(after) != 5 || after[4].Action != ActionCancelled {
		t.Errorf("entries after the downgrade = %+v", after)
	}
}

// Existing users keep the cleanups that are still in their activity log.
func TestMigration_CopiesDeletionsToRecords(t *testing.T) {
	gormDB := openTestDB(t)
	sqlDB, err := gormDB.DB()
	if err != nil {
		t.Fatal(err)
	}
	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(sqlDB, "migrations", 28); err != nil {
		t.Fatal(err)
	}
	disk := DiskGroup{MountPath: "/movies"}
	if err := gormDB.Create(&disk).Error; err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-time.Hour)
	for _, e := range []AuditLogEntry{
		{Action: ActionPendingDelete, DiskGroupID: &disk.ID},
		{Action: ActionDeleted, DiskGroupID: &disk.ID},
		{Action: ActionDryDelete, DiskGroupID: &disk.ID},
		{Action: ActionDeleted}, // Its disk is unknown
	} {
		e.MediaName, e.MediaType, e.SizeBytes, e.CreatedAt = "Serenity", "movie", 1000, at
		if err := gormDB.Create(&e).Error; err != nil {
			t.Fatal(err)
		}
	}

	if err := goose.UpTo(sqlDB, "migrations", 29); err != nil {
		t.Fatal(err)
	}
	var records []DeletionRecord
	if err := gormDB.Find(&records).Error; err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].DiskGroupID != disk.ID || records[0].SizeBytes != 1000 || !records[0].DeletedAt.Equal(at) {
		t.Errorf("records = %+v", records)
	}
}
