package db

import (
	"testing"
)

// TestSeedDefaultPreferences_CreatesRowOnEmptyDatabase checks that a fresh
// database gets the default preferences row.
func TestSeedDefaultPreferences_CreatesRowOnEmptyDatabase(t *testing.T) {
	database := openTestDB(t)
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("Failed to get sql.DB: %v", err)
	}
	if err := RunMigrations(sqlDB); err != nil {
		t.Fatalf("Migration failed: %v", err)
	}
	// Startup repairs the schema before anything reads preferences.
	if err := AutoMigrateAll(database); err != nil {
		t.Fatalf("Schema fixups failed: %v", err)
	}

	pref, err := seedDefaultPreferences(database)
	if err != nil {
		t.Fatalf("seedDefaultPreferences failed: %v", err)
	}
	if pref.ID != 1 || pref.PollIntervalSeconds != 300 || pref.LogLevel != LogLevelInfo {
		t.Errorf("unexpected seeded preferences: %+v", pref)
	}

	var count int64
	database.Model(&PreferenceSet{}).Count(&count)
	if count != 1 {
		t.Errorf("expected 1 preferences row, got %d", count)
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
	// Startup repairs the schema before anything reads preferences.
	if err := AutoMigrateAll(database); err != nil {
		t.Fatalf("Schema fixups failed: %v", err)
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
