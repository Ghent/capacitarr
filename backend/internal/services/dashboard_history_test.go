package services

import (
	"maps"
	"testing"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/db/dbtest"
)

func TestDashboardHistory_UsesTheFinestUsageStored(t *testing.T) {
	svc := newTestMetricsService(t)
	now := time.Now().UTC()
	disk := db.DiskGroup{MountPath: "/media", TotalBytes: 100}
	if err := svc.db.Create(&disk).Error; err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		resolution string
		age        time.Duration
		used       int64
	}{
		{"weekly", 80 * 24 * time.Hour, 1},
		{"daily", 40 * 24 * time.Hour, 2},
		{"weekly", 30 * 24 * time.Hour, 99}, // Covered by the daily average
		{"daily", 24 * time.Hour, 98},       // Covered by the hourly averages
		{"hourly", 48 * time.Hour, 3},
		{"hourly", 30 * time.Minute, 97}, // Covered by the measurements
		{"raw", time.Hour, 4},
		{"raw", time.Minute, 5},
	} {
		if err := svc.db.Create(&db.LibraryHistory{
			Timestamp: now.Add(-r.age), TotalCapacity: 100, UsedCapacity: r.used, Resolution: r.resolution, DiskGroupID: &disk.ID,
		}).Error; err != nil {
			t.Fatal(err)
		}
	}

	history, err := svc.GetDashboardHistory(DashboardHistoryDays * 24 * time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(history.Disks) != 1 || len(history.Disks[0].Points) != 5 {
		t.Fatalf("expected one disk with 5 points, got %+v", history.Disks)
	}
	for i, p := range history.Disks[0].Points {
		if p.UsedBytes != int64(i+1) {
			t.Errorf("point %d: expected %d used, got %d", i, i+1, p.UsedBytes)
		}
	}
}

func TestDashboardHistory_KeepsUnusualRuns(t *testing.T) {
	svc := newTestMetricsService(t)
	hour := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Hour)
	for i, ms := range []int64{2000, 2100, 9000, 1900, 2050} {
		at := hour.Add(time.Duration(i) * 5 * time.Minute)
		if err := svc.db.Create(&db.EngineRunStats{RunAt: at, CompletedAt: &at, DurationMs: ms}).Error; err != nil {
			t.Fatal(err)
		}
	}

	history, err := svc.GetDashboardHistory(7 * 24 * time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	runs := history.Runs
	if len(runs.Points) != 1 || runs.Points[0].DurationMs != 9000 || !runs.Points[0].Timestamp.Equal(hour.Add(10*time.Minute)) {
		t.Errorf("expected only the slowest run of the hour, got %+v", runs.Points)
	}
	if runs.TypicalMs != 2050 || runs.SlowestMs != 9000 {
		t.Errorf("expected 2050 typical and 9000 slowest, got %d and %d", runs.TypicalMs, runs.SlowestMs)
	}

	history, err = svc.GetDashboardHistory(72 * time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if history.Runs.SlowestMs != 9000 {
		t.Errorf("expected the run in a shorter range too, got %d", history.Runs.SlowestMs)
	}
}

func TestDashboardHistory_ShowsDeletionsAfterTheLogIsPruned(t *testing.T) {
	svc := newTestMetricsService(t)
	log := NewAuditLogService(svc.db)
	disks := []db.DiskGroup{{MountPath: "/movies"}, {MountPath: "/shows"}}
	if err := svc.db.Create(&disks).Error; err != nil {
		t.Fatal(err)
	}
	for _, d := range []struct {
		name   string
		disk   *uint
		size   int64
		result func(uint) error
	}{
		{"Serenity", &disks[0].ID, 10, log.LogDeleted},
		{"Serenity 2", &disks[0].ID, 5, log.LogDeleted},
		{"Firefly", &disks[1].ID, 7, log.LogDeleted},
		{"Firefly", &disks[1].ID, 100, log.LogFailed},
		{"Firefly", &disks[1].ID, 100, func(uint) error { return nil }}, // Never confirmed
		{"Serenity", nil, 100, log.LogDeleted},                          // Its disk is unknown
	} {
		id, err := log.LogSent(db.AuditLogEntry{MediaName: d.name, MediaType: "movie", SizeBytes: d.size, DiskGroupID: d.disk})
		if err != nil {
			t.Fatal(err)
		}
		if err := d.result(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.db.Where("1 = 1").Delete(&db.AuditLogEntry{}).Error; err != nil {
		t.Fatal(err)
	}

	history, err := svc.GetDashboardHistory(DashboardHistoryDays * 24 * time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[uint][2]int64)
	for _, c := range history.Cleanups {
		sum := got[c.DiskGroupID]
		got[c.DiskGroupID] = [2]int64{sum[0] + int64(c.Deleted), sum[1] + c.FreedBytes}
	}
	want := map[uint][2]int64{disks[0].ID: {2, 15}, disks[1].ID: {1, 7}}
	if !maps.Equal(got, want) {
		t.Errorf("expected %v, got %v", want, got)
	}
}

// The log entry and the record must never disagree.
func TestLogDeleted_WritesBothOrNeither(t *testing.T) {
	svc := newTestMetricsService(t)
	log := NewAuditLogService(svc.db)
	disk := db.DiskGroup{MountPath: "/movies"}
	if err := svc.db.Create(&disk).Error; err != nil {
		t.Fatal(err)
	}
	id, err := log.LogSent(db.AuditLogEntry{MediaName: "Serenity", MediaType: "movie", DiskGroupID: &disk.ID})
	if err != nil {
		t.Fatal(err)
	}
	dbtest.Fail(t, svc.db, dbtest.Create, "deletion_records", 0)
	if err := log.LogDeleted(id); err == nil {
		t.Error("expected an error")
	}
	var deleted int64
	if err := svc.db.Model(&db.AuditLogEntry{}).Where("action = ?", db.ActionDeleted).Count(&deleted).Error; err != nil {
		t.Fatal(err)
	}
	if deleted != 0 {
		t.Errorf("expected no log entry without its record, got %d", deleted)
	}
}

func TestPruneDeletionRecords(t *testing.T) {
	svc := newTestMetricsService(t)
	disk := db.DiskGroup{MountPath: "/movies"}
	if err := svc.db.Create(&disk).Error; err != nil {
		t.Fatal(err)
	}
	for _, days := range []int{0, 89, 91} {
		if err := svc.db.Create(&db.DeletionRecord{DiskGroupID: disk.ID, DeletedAt: time.Now().UTC().AddDate(0, 0, -days)}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if deleted, err := svc.PruneDeletionRecords(DashboardHistoryDays); err != nil || deleted != 1 {
		t.Errorf("expected 1 record to be deleted, got %d, %v", deleted, err)
	}
	if err := svc.db.Delete(&disk).Error; err != nil {
		t.Fatal(err)
	}
	var left int64
	if err := svc.db.Model(&db.DeletionRecord{}).Count(&left).Error; err != nil || left != 0 {
		t.Errorf("expected a removed disk's records to be gone, got %d, %v", left, err)
	}
}

func TestPruneOldStats_KeepsByAge(t *testing.T) {
	svc := newTestMetricsService(t)
	for _, days := range []int{0, 89, 91, 200} {
		if err := svc.db.Create(&db.EngineRunStats{RunAt: time.Now().UTC().AddDate(0, 0, -days)}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if deleted, err := svc.engine.PruneOldStats(DashboardHistoryDays); err != nil || deleted != 2 {
		t.Errorf("expected 2 runs to be deleted, got %d, %v", deleted, err)
	}
}
