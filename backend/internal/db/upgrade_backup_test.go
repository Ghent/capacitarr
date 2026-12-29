package db

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3/gormlite"
	"github.com/pressly/goose/v3"
	"gorm.io/gorm"

	"capacitarr/internal/config"
)

// openFileDB opens a database file the way Init does, without migrating it.
func openFileDB(t *testing.T, path string) *gorm.DB {
	t.Helper()
	database, err := gorm.Open(gormlite.Open(buildDSN(path)), &gorm.Config{})
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	return database
}

func closeDB(t *testing.T, database *gorm.DB) {
	t.Helper()
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("get sql.DB: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

// createV4Database writes a database as v4.0.0 left it (schema 22).
func createV4Database(t *testing.T, path string) {
	t.Helper()
	database := openFileDB(t, path)
	defer closeDB(t, database)
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("get sql.DB: %v", err)
	}
	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatalf("set dialect: %v", err)
	}
	if err := goose.UpTo(sqlDB, "migrations", 22); err != nil {
		t.Fatalf("migrate to 22: %v", err)
	}
	for _, stmt := range []string{
		`ALTER TABLE preference_sets RENAME COLUMN execution_mode TO default_disk_group_mode`,
		`INSERT INTO preference_sets (id, poll_interval_seconds) VALUES (1, 600)`,
	} {
		if err := database.Exec(stmt).Error; err != nil {
			t.Fatalf("setup: %v", err)
		}
	}
}

func readVersion(t *testing.T, path string) int64 {
	t.Helper()
	database := openFileDB(t, path)
	defer closeDB(t, database)
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("get sql.DB: %v", err)
	}
	version, err := schemaVersion(sqlDB)
	if err != nil {
		t.Fatalf("schemaVersion: %v", err)
	}
	return version
}

func backupFiles(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "backups", "*"))
	if err != nil {
		t.Fatalf("list backups: %v", err)
	}
	for i := range files {
		files[i] = filepath.Base(files[i])
	}
	return files
}

func TestInit_BacksUpBeforeUpgrade(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "capacitarr.db")
	createV4Database(t, path)

	// Leftovers of an earlier attempt must not get in the way.
	backup := filepath.Join(dir, "backups", "pre-upgrade-schema-22.db")
	if err := os.MkdirAll(filepath.Dir(backup), 0o750); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{backup, filepath.Join(filepath.Dir(backup), unfinishedBackup)} {
		if err := os.WriteFile(name, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	database, err := Init(&config.Config{Database: path})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	closeDB(t, database)

	if files := backupFiles(t, dir); len(files) != 1 || files[0] != "pre-upgrade-schema-22.db" {
		t.Fatalf("backup files = %v, want only pre-upgrade-schema-22.db", files)
	}
	if v := readVersion(t, backup); v != 22 {
		t.Errorf("backup has schema %d, want 22 (from before the upgrade)", v)
	}
	copied := openFileDB(t, backup)
	defer closeDB(t, copied)
	var interval int
	if err := copied.Raw("SELECT poll_interval_seconds FROM preference_sets WHERE id = 1").Scan(&interval).Error; err != nil || interval != 600 {
		t.Errorf("backup poll interval = %d, err %v, want 600", interval, err)
	}
}

func TestInit_NoBackupWithoutUpgrade(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{Database: filepath.Join(dir, "capacitarr.db")}
	for _, start := range []string{"new install", "start with nothing to migrate"} {
		database, err := Init(cfg)
		if err != nil {
			t.Fatalf("%s: %v", start, err)
		}
		closeDB(t, database)
		if files := backupFiles(t, dir); len(files) != 0 {
			t.Errorf("%s created %v", start, files)
		}
	}
}

func TestInit_FailedBackupStopsUpgrade(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "capacitarr.db")
	createV4Database(t, path)
	// A file in place of the folder makes the backup fail, even as root.
	if err := os.WriteFile(filepath.Join(dir, "backups"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := Init(&config.Config{Database: path}); err == nil {
		t.Fatal("Init succeeded without a backup")
	}
	if v := readVersion(t, path); v != 22 {
		t.Errorf("database has schema %d, want 22 (unchanged)", v)
	}
}

func TestPruneUpgradeBackups_KeepsNewestAndOtherFiles(t *testing.T) {
	dir := t.TempDir()
	backups := filepath.Join(dir, "backups")
	if err := os.Mkdir(backups, 0o750); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// Oldest first. The name order differs, because the age decides.
	for i, name := range []string{
		"capacitarr-20260101.db", "pre-upgrade-schema-9.db", "pre-upgrade-schema-25.db",
		"pre-upgrade-schema-22.db", "pre-upgrade-schema-5.db",
	} {
		file := filepath.Join(backups, name)
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		modified := now.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(file, modified, modified); err != nil {
			t.Fatal(err)
		}
	}

	pruneUpgradeBackups(backups)

	want := []string{"capacitarr-20260101.db", "pre-upgrade-schema-22.db", "pre-upgrade-schema-25.db", "pre-upgrade-schema-5.db"}
	got := backupFiles(t, dir)
	if len(got) != len(want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("files = %v, want %v", got, want)
		}
	}
}
