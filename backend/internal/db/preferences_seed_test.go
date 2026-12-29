package db

import (
	"path/filepath"
	"testing"
	"time"

	"capacitarr/internal/config"
)

// TestInit_SeedsDefaultPreferencesOnNewInstall runs the real startup sequence on
// an empty database. Init only logs a failed seed, so the stored row is checked.
func TestInit_SeedsDefaultPreferencesOnNewInstall(t *testing.T) {
	database, err := Init(&config.Config{Database: filepath.Join(t.TempDir(), "capacitarr.db")})
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("Failed to get sql.DB: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	var rows []PreferenceSet
	if err := database.Find(&rows).Error; err != nil {
		t.Fatalf("Failed to load preferences: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("got %d preferences rows, want 1", len(rows))
	}
	got := rows[0]
	got.UpdatedAt = time.Time{}
	want := PreferenceSet{
		ID:                        1,
		LogLevel:                  LogLevelInfo,
		AuditLogRetentionDays:     30,
		PollIntervalSeconds:       300,
		DefaultDiskGroupMode:      ModeDryRun,
		TiebreakerMethod:          TiebreakerSizeDesc,
		DeletionsEnabled:          true,
		SnoozeDurationHours:       24,
		CheckForUpdates:           true,
		DeletionQueueDelaySeconds: 30,
		DeadContentMinDays:        90,
		StaleContentDays:          180,
		SunsetDays:                30,
		SunsetLabel:               "capacitarr-sunset",
		PosterOverlayStyle:        "countdown",
		SunsetRescoreEnabled:      true,
		SavedDurationDays:         7,
		SavedLabel:                "capacitarr-saved",
		BackupRetentionDays:       7,
		DiskGroupGracePeriodDays:  7,
		SessionLifetimeDays:       DefaultSessionLifetimeDays,
	}
	if got != want {
		t.Errorf("seeded preferences differ\n got: %+v\nwant: %+v", got, want)
	}
}

// TestSeedDefaultPreferences_KeepsChangedPreferences checks that startup leaves
// a preferences row the user has changed alone. Deletions are turned off, as
// they are on a real install that has disabled them.
func TestSeedDefaultPreferences_KeepsChangedPreferences(t *testing.T) {
	database := openTestDB(t)
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("Failed to get sql.DB: %v", err)
	}
	if err := RunMigrations(sqlDB); err != nil {
		t.Fatalf("Migration failed: %v", err)
	}

	if _, err := seedDefaultPreferences(database); err != nil {
		t.Fatalf("first seed failed: %v", err)
	}
	if err := database.Model(&PreferenceSet{}).Where("id = ?", 1).
		Updates(map[string]any{"deletions_enabled": false, "poll_interval_seconds": 600}).Error; err != nil {
		t.Fatalf("Failed to change preferences: %v", err)
	}

	// A restart seeds again.
	pref, err := seedDefaultPreferences(database)
	if err != nil {
		t.Fatalf("seeding over existing preferences failed: %v", err)
	}
	if pref.DeletionsEnabled {
		t.Error("returned preferences have deletions enabled, want the stored value (disabled)")
	}

	var stored PreferenceSet
	if err := database.First(&stored, 1).Error; err != nil {
		t.Fatalf("Failed to reload preferences: %v", err)
	}
	if stored.DeletionsEnabled {
		t.Error("stored deletions_enabled was changed, want false")
	}
	if stored.PollIntervalSeconds != 600 {
		t.Errorf("stored poll_interval_seconds = %d, want 600", stored.PollIntervalSeconds)
	}

	var count int64
	database.Model(&PreferenceSet{}).Count(&count)
	if count != 1 {
		t.Errorf("expected 1 preferences row, got %d", count)
	}
}
