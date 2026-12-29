package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
)

const (
	// Must not start with "capacitarr-", so that daily backup rotation leaves
	// these files alone.
	upgradeBackupPrefix = "pre-upgrade-schema-"
	upgradeBackupSuffix = ".db"
	upgradeBackupsKept  = 3

	// One fixed name, so that the next copy cleans up after an interrupted one.
	unfinishedBackup = "unfinished-backup.tmp"
)

// backupBeforeMigrations copies an existing database to the backups folder when
// migrations are about to change it. New databases and databases that are up to
// date are left alone. An error means there is no copy, so the caller must not
// run the migrations.
//
// The file is named after the schema version it holds, so retrying a failed
// upgrade replaces its own copy instead of pushing out older ones.
func backupBeforeMigrations(sqlDB *sql.DB, dbPath string) error {
	current, err := schemaVersion(sqlDB)
	if err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if current == 0 {
		return nil
	}
	target, err := latestMigration()
	if err != nil {
		return err
	}
	if current >= target {
		return nil
	}

	dir := filepath.Join(filepath.Dir(dbPath), "backups")
	dest := filepath.Join(dir, fmt.Sprintf("%s%d%s", upgradeBackupPrefix, current, upgradeBackupSuffix))
	slog.Info("Backing up the database before upgrading it", "component", "db",
		"path", dest, "fromSchema", current, "toSchema", target)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create backup folder: %w", err)
	}
	if err := CopyDatabase(sqlDB, dest); err != nil {
		return err
	}
	slog.Info("Database backed up. To undo the upgrade, restore this file and start the previous version",
		"component", "db", "path", dest)

	pruneUpgradeBackups(dir)
	return nil
}

// schemaVersion returns the last applied migration, or 0 for a new database.
func schemaVersion(sqlDB *sql.DB) (int64, error) {
	ctx := context.Background()
	var tables int
	if err := sqlDB.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'goose_db_version'").Scan(&tables); err != nil || tables == 0 {
		return 0, err
	}
	var version int64
	err := sqlDB.QueryRowContext(ctx, "SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version").Scan(&version)
	return version, err
}

// latestMigration returns the newest migration in this build.
func latestMigration() (int64, error) {
	goose.SetBaseFS(embedMigrations)
	all, err := goose.CollectMigrations("migrations", 0, math.MaxInt64)
	if err != nil {
		return 0, fmt.Errorf("list migrations: %w", err)
	}
	last, err := all.Last()
	if err != nil {
		return 0, fmt.Errorf("list migrations: %w", err)
	}
	return last.Version, nil
}

// CopyDatabase writes a copy of the open database to dest. An existing file is
// only replaced once the new copy is complete. Copies to the same folder share
// one temporary file, so they must not run at the same time.
func CopyDatabase(sqlDB *sql.DB, dest string) (err error) {
	tmp := filepath.Join(filepath.Dir(dest), unfinishedBackup)
	// A copy that was interrupted may be left over, and VACUUM INTO refuses to
	// write to an existing file.
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove unfinished backup: %w", err)
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := sqlDB.ExecContext(context.Background(), "VACUUM INTO ?", tmp); err != nil {
		return fmt.Errorf("write backup: %w", err)
	}
	// VACUUM INTO does not wait for the file to reach the disk.
	if err := syncFile(tmp); err != nil {
		return fmt.Errorf("write backup: %w", err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		return fmt.Errorf("save backup: %w", err)
	}
	return nil
}

func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // G304: the path is built from the configured database path
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// pruneUpgradeBackups keeps the most recent copies. Failing to remove an old one
// is not a reason to stop the upgrade.
func pruneUpgradeBackups(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		slog.Warn("Could not look for old upgrade backups", "component", "db", "error", err)
		return
	}
	type backup struct {
		path    string
		modTime time.Time
	}
	var backups []backup
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, upgradeBackupPrefix) || !strings.HasSuffix(name, upgradeBackupSuffix) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			slog.Warn("Could not read an old upgrade backup", "component", "db", "file", name, "error", err)
			continue
		}
		backups = append(backups, backup{filepath.Join(dir, name), info.ModTime()})
	}
	sort.Slice(backups, func(i, j int) bool { return backups[i].modTime.After(backups[j].modTime) })
	for _, old := range backups[min(len(backups), upgradeBackupsKept):] {
		if err := os.Remove(old.path); err != nil {
			slog.Warn("Could not remove an old upgrade backup", "component", "db", "path", old.path, "error", err)
		}
	}
}
