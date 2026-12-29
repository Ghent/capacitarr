package jobs

import (
	"testing"
	"time"

	"capacitarr/internal/config"
	"capacitarr/internal/db"
	"capacitarr/internal/db/dbtest"
	"capacitarr/internal/engine"
	"capacitarr/internal/events"
	"capacitarr/internal/integrations"
	"capacitarr/internal/services"

	_ "github.com/ncruces/go-sqlite3/embed" // load the embedded SQLite WASM binary
	"github.com/ncruces/go-sqlite3/gormlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// setupCronTestDB creates an in-memory SQLite database with migrations applied,
// seeds default preferences, and returns a service registry suitable for cron tests.
func setupCronTestDB(t *testing.T) *services.Registry {
	t.Helper()

	database, err := gorm.Open(gormlite.Open(":memory:"), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		t.Fatalf("Failed to open in-memory SQLite: %v", err)
	}

	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("Failed to get underlying sql.DB: %v", err)
	}

	sqlDB.SetMaxOpenConns(1)

	if err := db.RunMigrations(sqlDB); err != nil {
		t.Fatalf("Failed to run migrations: %v", err)
	}

	pref := db.PreferenceSet{
		ID:                    1,
		DefaultDiskGroupMode:  db.ModeDryRun,
		LogLevel:              db.LogLevelInfo,
		AuditLogRetentionDays: 30,
		PollIntervalSeconds:   300,
	}
	if err := database.FirstOrCreate(&pref, db.PreferenceSet{ID: 1}).Error; err != nil {
		t.Fatalf("Failed to seed preferences: %v", err)
	}

	bus := events.NewEventBus()
	t.Cleanup(func() { bus.Close() })

	cfg := &config.Config{JWTSecret: "test"}
	reg := services.NewRegistry(database, bus, cfg)
	reg.InitVersion("v0.0.0-test")

	return reg
}

func TestStart_ReturnsValidScheduler(t *testing.T) {
	reg := setupCronTestDB(t)

	c := Start(reg)
	if c == nil {
		t.Fatal("Expected Start() to return a non-nil *cron.Cron")
	}
	t.Cleanup(func() { c.Stop() })
}

func TestStart_RegistersExpectedEntries(t *testing.T) {
	reg := setupCronTestDB(t)

	c := Start(reg)
	t.Cleanup(func() { c.Stop() })

	entries := c.Entries()
	// Expected: hourly rollup, daily rollup, weekly rollup, monthly prune,
	// engine stats prune, activity prune, audit log prune, database backup, sunset expiry
	if len(entries) != 9 {
		t.Errorf("Expected 9 cron entries, got %d", len(entries))
	}
}

func TestStart_StopCleanly(t *testing.T) {
	reg := setupCronTestDB(t)

	c := Start(reg)

	// Stopping should not panic
	c.Stop()
}

func TestWrapJob_RecoversPanic(_ *testing.T) {
	wrapped := wrapJob("test", func() {
		panic("boom")
	})
	wrapped() // must not panic
}

// A hold is saved when its score has dropped since it was queued. If an input of
// the score cannot be loaded, the drop may not be real, so the hold must stay.
func TestProcessSunset_RescoresOnlyWithAllInputs(t *testing.T) {
	tests := []struct {
		name       string
		failTable  string
		wantStatus string
	}{
		{"all inputs loaded", "", db.SunsetStatusSaved},
		{"preferences failed", "preference_sets", db.SunsetStatusPending},
		{"weights failed", "scoring_factor_weights", db.SunsetStatusPending},
		{"rules failed", "custom_rules", db.SunsetStatusPending},
		{"integrations failed", "integration_configs", db.SunsetStatusPending},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := setupCronTestDB(t)
			seedDroppedHold(t, reg)
			if tt.failTable != "" {
				dbtest.Fail(t, reg.DB, dbtest.Read, tt.failTable, 0)
			}

			processSunset(reg)

			var hold db.SunsetQueueItem
			if err := reg.DB.First(&hold).Error; err != nil {
				t.Fatalf("Failed to load the hold: %v", err)
			}
			if hold.Status != tt.wantStatus {
				t.Errorf("status = %q, want %q", hold.Status, tt.wantStatus)
			}
		})
	}
}

// seedDroppedHold queues a hold with a high score and caches a library in which
// the same show now scores low.
func seedDroppedHold(t *testing.T, reg *services.Registry) {
	t.Helper()
	integration := db.IntegrationConfig{Type: "sonarr", Name: "Sonarr", URL: "http://sonarr.invalid", APIKey: "key"}
	group := db.DiskGroup{MountPath: "/media", TotalBytes: 100, UsedBytes: 50}
	weight := db.ScoringFactorWeight{FactorKey: "file_size", Weight: 10}
	for _, row := range []any{&integration, &group, &weight} {
		if err := reg.DB.Create(row).Error; err != nil {
			t.Fatalf("Failed to seed %T: %v", row, err)
		}
	}
	hold := db.SunsetQueueItem{
		MediaName: "Firefly", MediaType: "show", IntegrationID: integration.ID, ExternalID: "ext-1",
		SizeBytes: 50 << 30, Score: 1.0, DiskGroupID: group.ID, Trigger: db.TriggerEngine,
		Status: db.SunsetStatusPending, DeletionDate: time.Now().UTC().AddDate(0, 0, 30),
	}
	if err := reg.DB.Create(&hold).Error; err != nil {
		t.Fatalf("Failed to seed the hold: %v", err)
	}
	reg.Preview.SetPreviewCache([]integrations.MediaItem{{
		Title: "Firefly", Type: integrations.MediaTypeShow, IntegrationID: integration.ID, ExternalID: "ext-1",
		SizeBytes: 2 << 30,
	}}, db.PreferenceSet{}, nil, nil, engine.NewEvaluationContext(nil, nil))
}
