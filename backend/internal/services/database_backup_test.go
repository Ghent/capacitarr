package services

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ncruces/go-sqlite3/gormlite"
	"gorm.io/gorm"

	"capacitarr/internal/db"
)

func TestRunScheduledBackup_SameDay(t *testing.T) {
	database := setupTestDB(t)
	svc := NewDatabaseBackupService(database, newTestBus(t), filepath.Join(t.TempDir(), "capacitarr.db"))
	setInterval := func(seconds int) {
		t.Helper()
		if err := database.Model(&db.PreferenceSet{}).Where("id = 1").Update("poll_interval_seconds", seconds).Error; err != nil {
			t.Fatalf("update preferences: %v", err)
		}
	}
	// checkBackup expects one backup file, holding the given setting.
	checkBackup := func(want int) {
		t.Helper()
		files, err := os.ReadDir(svc.backupDir)
		if err != nil || len(files) != 1 {
			t.Fatalf("backup folder has %v (err %v), want one file", files, err)
		}
		backup, err := gorm.Open(gormlite.Open(filepath.Join(svc.backupDir, files[0].Name())), &gorm.Config{})
		if err != nil {
			t.Fatalf("open backup: %v", err)
		}
		sqlDB, err := backup.DB()
		if err != nil {
			t.Fatalf("get sql.DB: %v", err)
		}
		defer func() { _ = sqlDB.Close() }()
		var pref db.PreferenceSet
		if err := backup.First(&pref, 1).Error; err != nil {
			t.Fatalf("read backup: %v", err)
		}
		if pref.PollIntervalSeconds != want {
			t.Errorf("backup poll interval = %d, want %d", pref.PollIntervalSeconds, want)
		}
	}

	setInterval(600)
	if err := svc.RunScheduledBackup(); err != nil {
		t.Fatalf("first backup: %v", err)
	}
	checkBackup(600)

	setInterval(900)
	if err := svc.RunScheduledBackup(); err != nil {
		t.Fatalf("second backup on the same day: %v", err)
	}
	checkBackup(900)

	// A failed backup must leave the good one alone.
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("get sql.DB: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := svc.RunScheduledBackup(); err == nil {
		t.Fatal("backup of a closed database succeeded")
	}
	checkBackup(900)
}
