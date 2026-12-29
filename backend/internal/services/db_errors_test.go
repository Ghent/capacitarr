package services

import (
	"errors"
	"testing"
	"time"

	"capacitarr/internal/config"
	"capacitarr/internal/db"
	"capacitarr/internal/db/dbtest"
	"capacitarr/internal/integrations"
)

// These tests check that a failed query is reported, and not taken for empty
// data, "not found", or a successful write.

func seedHold(t *testing.T, svc *SunsetService, externalID string, deletionDays int) {
	t.Helper()
	if err := svc.db.Create(&db.SunsetQueueItem{
		MediaName: "Firefly", MediaType: "show", IntegrationID: 1, ExternalID: externalID,
		SizeBytes: 100, Score: 1.0, DiskGroupID: 1, Trigger: db.TriggerEngine,
		DeletionDate: time.Now().UTC().AddDate(0, 0, deletionDays),
	}).Error; err != nil {
		t.Fatalf("Failed to seed hold: %v", err)
	}
}

func deletionForSunset(t *testing.T, svc *SunsetService) *DeletionService {
	t.Helper()
	deletionSvc := NewDeletionService(newTestBus(t), NewAuditLogService(svc.db))
	deletionSvc.SetDependencies(DeletionDeps{
		Settings:      &mockSettingsReader{deletionsEnabled: true, executionMode: db.ModeSunset},
		Engine:        &mockEngineStatsWriter{},
		Metrics:       &mockDeletionStatsWriter{},
		Approval:      &mockApprovalReturner{},
		Snoozer:       &mockApprovalSnoozer{},
		DiskGroups:    &mockDiskGroupModeReader{mode: db.ModeSunset},
		Clients:       &mockClientResolver{deleter: &mockIntegration{}},
		SunsetCleaner: &mockSunsetQueueCleaner{},
	})
	return deletionSvc
}

func TestEscalate_FailedQueryReleasesNothing(t *testing.T) {
	database, _, svc := setupSunsetTest(t)
	seedHold(t, svc, "expired", -1)
	seedHold(t, svc, "waiting", 20)
	deps := SunsetDeps{Deletion: deletionForSunset(t, svc)}

	restore := dbtest.Fail(t, database, dbtest.Read, "sunset_queue", 0)
	freed, released, err := svc.Escalate(1, 1000, deps)
	restore()

	if !errors.Is(err, dbtest.ErrInjected) || freed != 0 || released != 0 {
		t.Errorf("Escalate = %d, %d, %v; want 0, 0 and the database error", freed, released, err)
	}
	if n := deps.Deletion.QueueLen(); n != 0 {
		t.Errorf("queued %d deletions after a failed query", n)
	}
}

func TestEscalate_ExpiredBeforeHigherScore(t *testing.T) {
	database, _, svc := setupSunsetTest(t)
	seedHold(t, svc, "waiting", 20)
	seedHold(t, svc, "expired", -1)
	database.Model(&db.SunsetQueueItem{}).Where("external_id = ?", "expired").Update("score", 0.1)

	if _, released, err := svc.Escalate(1, 100, SunsetDeps{Deletion: deletionForSunset(t, svc)}); err != nil || released != 1 {
		t.Fatalf("released = %d, err = %v; want 1", released, err)
	}
	var claimed db.SunsetQueueItem
	if err := database.Where("expired_at IS NOT NULL").First(&claimed).Error; err != nil {
		t.Fatalf("load released hold: %v", err)
	}
	if claimed.ExternalID != "expired" {
		t.Errorf("released %q first, want the expired hold", claimed.ExternalID)
	}
}

func TestRescoreAndSave_FailedSaveIsNotReportedAsSaved(t *testing.T) {
	database, _, svc := setupSunsetTest(t)
	seedHold(t, svc, "ext-1", 30)
	dbtest.Fail(t, database, dbtest.Update, "sunset_queue", 0)

	saved, err := svc.RescoreAndSave(SunsetDeps{
		Preview: stubPreviewLibrary{items: []integrations.MediaItem{{
			Title: "Firefly", Type: integrations.MediaTypeShow, IntegrationID: 1, ExternalID: "ext-1",
			SizeBytes: 2 * 1024 * 1024 * 1024,
		}}},
	}, db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc}, map[string]int{"file_size": 10})
	if err != nil || saved != 0 {
		t.Errorf("RescoreAndSave = %d, %v; want 0 saved", saved, err)
	}
}

func TestQueueUserHold_FailedCheckIsAnError(t *testing.T) {
	database, _, svc := setupSunsetTest(t)
	dbtest.Fail(t, database, dbtest.Read, "sunset_queue", 0)

	created, err := svc.QueueUserHold(db.SunsetQueueItem{
		MediaName: "Firefly", MediaType: "show", IntegrationID: 1, ExternalID: "ext-1", DiskGroupID: 1,
	})
	if created || !errors.Is(err, dbtest.ErrInjected) {
		t.Errorf("QueueUserHold = %v, %v; want the database error", created, err)
	}
}

func TestPosterOverlay_FailedFlagWriteIsAnError(t *testing.T) {
	svc, deps, _, item := setupPosterOverlayTestFull(t)
	dbtest.Fail(t, svc.db, dbtest.Update, "sunset_queue", 0)

	if err := svc.UpdateOverlay(item, 5, "countdown", deps); !errors.Is(err, dbtest.ErrInjected) {
		t.Errorf("UpdateOverlay error = %v, want the database error", err)
	}
	if err := svc.RestoreOriginal(item, deps); !errors.Is(err, dbtest.ErrInjected) {
		t.Errorf("RestoreOriginal error = %v, want the database error", err)
	}
	// The restore is tried again, so the original must still be cached.
	if _, found, err := svc.cache.Get(svc.cacheKeyForCanonical(item)); err != nil || !found {
		t.Errorf("cached original: found = %v, err = %v", found, err)
	}
}

func TestUpdateThresholds_FailedReloadChangesNothing(t *testing.T) {
	database := setupTestDB(t)
	svc := NewDiskGroupService(database, newTestBus(t))
	group := db.DiskGroup{MountPath: "/data", TotalBytes: 1000, ThresholdPct: 85, TargetPct: 75, Mode: db.ModeDryRun}
	if err := database.Create(&group).Error; err != nil {
		t.Fatalf("Failed to seed disk group: %v", err)
	}

	restore := dbtest.Fail(t, database, dbtest.Read, "disk_groups", 1)
	_, err := svc.UpdateThresholds(group.ID, 90, 80, nil, db.ModeAuto, nil)
	restore()
	if !errors.Is(err, dbtest.ErrInjected) {
		t.Fatalf("UpdateThresholds error = %v, want the database error", err)
	}

	stored, err := svc.GetByID(group.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if stored.ThresholdPct != 85 || stored.Mode != db.ModeDryRun {
		t.Errorf("stored threshold %v and mode %q changed despite the error", stored.ThresholdPct, stored.Mode)
	}
}

func TestDiskGroupGetByID_TellsMissingFromFailed(t *testing.T) {
	database := setupTestDB(t)
	svc := NewDiskGroupService(database, newTestBus(t))

	if _, err := svc.GetByID(99); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing group: %v, want ErrNotFound", err)
	}
	dbtest.Fail(t, database, dbtest.Read, "disk_groups", 0)
	if _, err := svc.GetByID(99); !errors.Is(err, dbtest.ErrInjected) || errors.Is(err, ErrNotFound) {
		t.Errorf("failed query: %v, want the database error", err)
	}
}

func TestUpsertDryRun_FailedLookupDoesNotCreate(t *testing.T) {
	database := setupTestDB(t)
	svc := NewAuditLogService(database)
	entry := db.AuditLogEntry{MediaName: "Serenity", MediaType: "movie", ExternalID: "7", Action: db.ActionDryDelete}

	restore := dbtest.Fail(t, database, dbtest.Read, "audit_log", 0)
	err := svc.UpsertDryRun(entry)
	restore()
	if !errors.Is(err, dbtest.ErrInjected) {
		t.Errorf("UpsertDryRun error = %v, want the database error", err)
	}
	var count int64
	if err := database.Model(&db.AuditLogEntry{}).Count(&count).Error; err != nil || count != 0 {
		t.Errorf("count = %d, err = %v; want no entry", count, err)
	}
}

func TestRollupHistory_FailuresAreErrors(t *testing.T) {
	for _, op := range []dbtest.Op{dbtest.Read, dbtest.Create} {
		t.Run(string(op), func(t *testing.T) {
			database := setupTestDB(t)
			svc := &MetricsService{db: database}
			group := db.DiskGroup{MountPath: "/data", TotalBytes: 1000}
			if err := database.Create(&group).Error; err != nil {
				t.Fatalf("Failed to seed disk group: %v", err)
			}
			if err := svc.RecordLibraryHistory(group.ID, 1000, 500); err != nil {
				t.Fatalf("RecordLibraryHistory: %v", err)
			}
			dbtest.Fail(t, database, op, "library_histories", 0)

			now := time.Now().UTC()
			if err := svc.RollupHistory("raw", "hourly", now.Add(-time.Hour), now.Add(time.Hour)); !errors.Is(err, dbtest.ErrInjected) {
				t.Errorf("RollupHistory error = %v, want the database error", err)
			}
		})
	}
}

func TestRollupHistory_AveragesEachDiskGroup(t *testing.T) {
	database := setupTestDB(t)
	svc := &MetricsService{db: database}
	first := db.DiskGroup{MountPath: "/movies", TotalBytes: 1000}
	second := db.DiskGroup{MountPath: "/shows", TotalBytes: 5000}
	for _, group := range []*db.DiskGroup{&first, &second} {
		if err := database.Create(group).Error; err != nil {
			t.Fatalf("Failed to seed disk group: %v", err)
		}
	}
	end := time.Now().UTC().Truncate(time.Hour)
	start := end.Add(-time.Hour)
	rows := []db.LibraryHistory{
		{DiskGroupID: &first.ID, Timestamp: start, TotalCapacity: 1000, UsedCapacity: 100, Resolution: "raw"},
		{DiskGroupID: &first.ID, Timestamp: start.Add(30 * time.Minute), TotalCapacity: 2000, UsedCapacity: 301, Resolution: "raw"},
		{DiskGroupID: &second.ID, Timestamp: start.Add(time.Minute), TotalCapacity: 5000, UsedCapacity: 4000, Resolution: "raw"},
		// Not part of the rollup: too early, too late, and another resolution.
		{DiskGroupID: &first.ID, Timestamp: start.Add(-time.Minute), TotalCapacity: 9000, UsedCapacity: 9000, Resolution: "raw"},
		{DiskGroupID: &first.ID, Timestamp: end, TotalCapacity: 9000, UsedCapacity: 9000, Resolution: "raw"},
		{DiskGroupID: &first.ID, Timestamp: start, TotalCapacity: 9000, UsedCapacity: 9000, Resolution: "daily"},
	}
	if err := database.Create(&rows).Error; err != nil {
		t.Fatalf("Failed to seed history: %v", err)
	}

	if err := svc.RollupHistory("raw", "hourly", start, end); err != nil {
		t.Fatalf("RollupHistory: %v", err)
	}

	var got []db.LibraryHistory
	if err := database.Where("resolution = ?", "hourly").Order("disk_group_id").Find(&got).Error; err != nil {
		t.Fatalf("Failed to load the rollup: %v", err)
	}
	want := []struct {
		group       uint
		total, used int64
	}{{first.ID, 1500, 200}, {second.ID, 5000, 4000}}
	if len(got) != len(want) {
		t.Fatalf("got %d rollup rows, want %d", len(got), len(want))
	}
	for i, w := range want {
		g := got[i]
		if g.DiskGroupID == nil || *g.DiskGroupID != w.group || g.TotalCapacity != w.total || g.UsedCapacity != w.used || !g.Timestamp.Equal(start) {
			t.Errorf("row %d = %+v, want group %d with total %d and used %d at %v", i, g, w.group, w.total, w.used, start)
		}
	}
}

func TestIncrementLifetimeStats_FailureIsAnError(t *testing.T) {
	database := setupTestDB(t)
	svc := &MetricsService{db: database}
	dbtest.Fail(t, database, dbtest.Update, "lifetime_stats", 0)
	if err := svc.IncrementEngineRuns(); !errors.Is(err, dbtest.ErrInjected) {
		t.Errorf("IncrementEngineRuns error = %v, want the database error", err)
	}
	if err := svc.IncrementDeletionStats(100); !errors.Is(err, dbtest.ErrInjected) {
		t.Errorf("IncrementDeletionStats error = %v, want the database error", err)
	}
}

func TestValidateAPIKey_UpgradesLegacyKey(t *testing.T) {
	database := setupTestDB(t)
	svc := NewAuthService(database, newTestBus(t), &config.Config{JWTSecret: "test"})
	if err := database.Create(&db.AuthConfig{Username: "admin", Password: "x", APIKey: "legacy-key"}).Error; err != nil {
		t.Fatalf("Failed to seed account: %v", err)
	}

	// The first use matches the plaintext key, the second its stored hash.
	for _, use := range []string{"first", "second"} {
		user, err := svc.ValidateAPIKey("legacy-key")
		if err != nil {
			t.Fatalf("%s use: %v", use, err)
		}
		if user.Username != "admin" || user.APIKey != HashAPIKey("legacy-key") {
			t.Errorf("%s use returned user %q with key %q, want admin with the hashed key", use, user.Username, user.APIKey)
		}
	}
}

func TestValidateAPIKey_FailedUpgradeAndLookup(t *testing.T) {
	database := setupTestDB(t)
	svc := NewAuthService(database, newTestBus(t), &config.Config{JWTSecret: "test"})
	if err := database.Create(&db.AuthConfig{Username: "admin", Password: "x", APIKey: "legacy-key"}).Error; err != nil {
		t.Fatalf("Failed to seed account: %v", err)
	}

	// A legacy key is valid even if its upgrade to a hash fails.
	restore := dbtest.Fail(t, database, dbtest.Update, "auth_configs", 0)
	if _, err := svc.ValidateAPIKey("legacy-key"); err != nil {
		t.Errorf("valid key with a failed upgrade: %v", err)
	}
	restore()

	if _, err := svc.ValidateAPIKey("wrong"); !errors.Is(err, ErrInvalidAPIKey) {
		t.Errorf("wrong key: %v, want ErrInvalidAPIKey", err)
	}
	dbtest.Fail(t, database, dbtest.Read, "auth_configs", 0)
	if _, err := svc.ValidateAPIKey("legacy-key"); !errors.Is(err, dbtest.ErrInjected) || errors.Is(err, ErrInvalidAPIKey) {
		t.Errorf("failed lookup: %v, want the database error", err)
	}
}
