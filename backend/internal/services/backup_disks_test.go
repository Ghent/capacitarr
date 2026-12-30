package services

import (
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"capacitarr/internal/config"
	"capacitarr/internal/db"
	"capacitarr/internal/db/dbtest"
	"capacitarr/internal/services/backup"
)

var diskSections = ImportSections{DiskGroups: true}

func exportDisks(t *testing.T, reg *Registry) SettingsExportEnvelope {
	t.Helper()
	envelope, err := reg.Backup.Export(ExportSections{DiskGroups: true, Integrations: true}, "test")
	if err != nil {
		t.Fatal(err)
	}
	return *envelope
}

func importDisks(t *testing.T, reg *Registry, envelope SettingsExportEnvelope, sections ImportSections) *ImportResult {
	t.Helper()
	result, err := reg.Backup.CommitImport(envelope, sections, nil)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func choose(t *testing.T, reg *Registry, groupID uint, disks map[uint]int) {
	t.Helper()
	if err := reg.DiskGroup.ChooseDisks(groupID, disks); err != nil {
		t.Fatal(err)
	}
}

func setThreshold(t *testing.T, reg *Registry, number int, pct float64) {
	t.Helper()
	if err := reg.DB.Model(&db.DiskGroup{}).Where("disk_number = ?", number).Update("threshold_pct", pct).Error; err != nil {
		t.Fatal(err)
	}
}

func wantThresholds(t *testing.T, reg *Registry, want map[int]float64) {
	t.Helper()
	var groups []db.DiskGroup
	if err := reg.DB.Find(&groups).Error; err != nil {
		t.Fatal(err)
	}
	if len(groups) != len(want) {
		t.Errorf("got %d disks, want %d", len(groups), len(want))
	}
	for _, g := range groups {
		if g.ThresholdPct != want[g.DiskNumber] {
			t.Errorf("disk %d has threshold %v, want %v", g.DiskNumber, g.ThresholdPct, want[g.DiskNumber])
		}
	}
}

func setMode(t *testing.T, reg *Registry, mode string) {
	t.Helper()
	if err := reg.DB.Model(&db.DiskGroup{}).Where("1 = 1").Update("mode", mode).Error; err != nil {
		t.Fatal(err)
	}
}

// splitBackup returns a backup with Radarr (1 and 2) on disk 1 at 80%, and
// Sonarr (3) on disk 2 at 70%.
func splitBackup(t *testing.T) SettingsExportEnvelope {
	t.Helper()
	reg, group := mergedDisk(t)
	choose(t, reg, group.ID, map[uint]int{1: 1, 2: 1, 3: 2})
	setThreshold(t, reg, 1, 80)
	setThreshold(t, reg, 2, 70)
	return exportDisks(t, reg)
}

func TestBackup_WithoutChoicesHasNoDiskNumbers(t *testing.T) {
	reg, _ := mergedDisk(t)
	envelope := exportDisks(t, reg)
	if len(envelope.DiskChoices) != 0 || envelope.DiskGroups[0].DiskNumber != 0 {
		t.Errorf("got %+v and %+v, want no disk data", envelope.DiskChoices, envelope.DiskGroups)
	}
}

func TestBackup_RestoresASplit(t *testing.T) {
	envelope := splitBackup(t)
	reg, old := mergedDisk(t)
	result := importDisks(t, reg, envelope, diskSections)
	if result.DiskGroupsImported != 2 || result.DiskGroupsSkipped != 0 {
		t.Errorf("imported %d, skipped %d", result.DiskGroupsImported, result.DiskGroupsSkipped)
	}

	wantThresholds(t, reg, map[int]float64{1: 80, 2: 70})
	groups := groupsByNumber(t, reg)
	wantApps(t, groups[1], 1, 2)
	wantApps(t, groups[2], 3)
	for number, g := range groups {
		if g.Mode != db.ModeDryRun || g.TotalBytesOverride != nil {
			t.Errorf("disk %d: mode %s, custom size %v", number, g.Mode, g.TotalBytesOverride)
		}
	}
	if got := queued(t, reg, 3, groups[2].ID); len(got) != len(keptItems) {
		t.Errorf("Sonarr's items on its disk = %v, want %v", got, keptItems)
	}
	if got := queued(t, reg, 1, old.ID); len(got) != len(keptItems) {
		t.Errorf("Radarr's items on its disk = %v, want %v", got, keptItems)
	}
	var holds int64
	if err := reg.DB.Model(&db.SunsetQueueItem{}).Count(&holds).Error; err != nil || holds != 0 {
		t.Errorf("%d sunset holds left, error %v", holds, err)
	}
}

func TestBackup_SameChoicesOnlyUpdateThresholds(t *testing.T) {
	reg, group := mergedDisk(t)
	choose(t, reg, group.ID, map[uint]int{1: 1, 2: 1, 3: 2})
	setMode(t, reg, db.ModeAuto)
	envelope := exportDisks(t, reg)
	setThreshold(t, reg, 1, 50)
	setThreshold(t, reg, 2, 40)

	check := func() {
		t.Helper()
		wantThresholds(t, reg, map[int]float64{1: 90, 2: 90})
		for number, g := range groupsByNumber(t, reg) {
			if g.Mode != db.ModeAuto {
				t.Errorf("disk %d went to %s", number, g.Mode)
			}
		}
	}
	importDisks(t, reg, envelope, ImportSections{DiskGroups: true, Mode: backup.ImportModeSync})
	check()

	// An app that was added and placed after the backup does not get in the way.
	mustCreate(t, reg.DB, &db.IntegrationConfig{ID: 4, Type: "lidarr", Name: "lidarr", URL: "http://localhost", APIKey: "key"})
	mustCreate(t, reg.DB, &db.DiskChoice{MountPath: "/media", IntegrationID: 4, DiskNumber: 1})
	setThreshold(t, reg, 2, 40)
	importDisks(t, reg, envelope, diskSections)
	check()
}

// A disk is removed while its app is offline for long. Its choice stays.
func TestBackup_RestoresARemovedDisk(t *testing.T) {
	reg, group := mergedDisk(t)
	choose(t, reg, group.ID, map[uint]int{1: 1, 2: 1, 3: 2})
	setThreshold(t, reg, 2, 70)
	envelope := exportDisks(t, reg)
	mustCreate(t, reg.DB, &db.IntegrationConfig{ID: 4, Type: "lidarr", Name: "lidarr", URL: "http://localhost", APIKey: "key"})
	mustCreate(t, reg.DB, &db.DiskChoice{MountPath: "/media", IntegrationID: 4, DiskNumber: 1})
	if err := reg.DB.Where("disk_number = 2").Delete(&db.DiskGroup{}).Error; err != nil {
		t.Fatal(err)
	}

	if result := importDisks(t, reg, envelope, diskSections); result.DiskGroupsImported != 2 {
		t.Errorf("imported %d disks, want 2", result.DiskGroupsImported)
	}
	wantThresholds(t, reg, map[int]float64{1: 90, 2: 70})
	if mode := groupsByNumber(t, reg)[2].Mode; mode != db.ModeDryRun {
		t.Errorf("the restored disk is in %s, want dry-run", mode)
	}
}

func TestBackup_ImportRevivesAStaleDisk(t *testing.T) {
	reg, _ := mergedDisk(t)
	envelope := exportDisks(t, reg)
	if err := reg.DB.Model(&db.DiskGroup{}).Where("1 = 1").Update("stale_since", time.Now().Add(-48*time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	importDisks(t, reg, envelope, diskSections)
	groups, err := reg.DiskGroup.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].StaleSince != nil {
		t.Errorf("got %+v, want one active disk", groups)
	}
}

func TestBackup_OlderBackupKeepsTheSplit(t *testing.T) {
	for _, mode := range []string{backup.ImportModeMerge, backup.ImportModeSync} {
		t.Run(mode, func(t *testing.T) {
			reg, group := mergedDisk(t)
			size := int64(5000)
			older := SettingsExportEnvelope{Version: 1, DiskGroups: []DiskGroupExport{
				{MountPath: "/media", ThresholdPct: 66, TargetPct: 55, TotalBytesOverride: &size},
			}}
			choose(t, reg, group.ID, map[uint]int{1: 1, 2: 1, 3: 2})
			importDisks(t, reg, older, ImportSections{DiskGroups: true, Mode: mode})

			wantThresholds(t, reg, map[int]float64{1: 66, 2: 66})
			groups := groupsByNumber(t, reg)
			wantApps(t, groups[1], 1, 2)
			wantApps(t, groups[2], 3)
			// The custom size was meant for the disks together.
			if groups[1].TotalBytesOverride != nil || groups[2].TotalBytesOverride != nil {
				t.Error("the custom size was applied to several disks")
			}
		})
	}
}

func TestBackup_RestoresSharing(t *testing.T) {
	reg, group := mergedDisk(t)
	choose(t, reg, group.ID, map[uint]int{1: 1, 2: 1, 3: 1})
	envelope := exportDisks(t, reg)
	choose(t, reg, group.ID, map[uint]int{1: 1, 2: 1, 3: 2})

	importDisks(t, reg, envelope, diskSections)
	groups := groupsByNumber(t, reg)
	if len(groups) != 1 {
		t.Fatalf("got %d disks, want 1", len(groups))
	}
	wantApps(t, groups[1], 1, 2, 3)
}

// An app that cannot be placed must not end up on a disk by a guess.
func TestBackup_UnknownAppsPauseTheDisk(t *testing.T) {
	envelope := splitBackup(t)
	for name, change := range map[string]func(*gorm.DB) error{
		"renamed": func(tx *gorm.DB) error {
			return tx.Model(&db.IntegrationConfig{}).Where("id = 3").Update("name", "tv").Error
		},
		"same name twice": func(tx *gorm.DB) error {
			return tx.Model(&db.IntegrationConfig{}).Where("id = 2").Update("name", "sonarr").Error
		},
		"added since": func(tx *gorm.DB) error {
			if err := tx.Create(&db.IntegrationConfig{ID: 4, Type: "lidarr", Name: "lidarr", URL: "http://localhost", APIKey: "key"}).Error; err != nil {
				return err
			}
			return tx.Create(&db.DiskGroupIntegration{DiskGroupID: 1, IntegrationID: 4}).Error
		},
	} {
		t.Run(name, func(t *testing.T) {
			reg, _ := mergedDisk(t)
			if err := reg.DB.Model(&db.DiskGroup{}).Where("1 = 1").Update("awaiting_disk_choice", false).Error; err != nil {
				t.Fatal(err)
			}
			if err := change(reg.DB); err != nil {
				t.Fatal(err)
			}
			result := importDisks(t, reg, envelope, ImportSections{DiskGroups: true, Mode: backup.ImportModeSync})
			if result.DiskGroupsSkipped != 2 || result.DiskGroupsImported != 0 {
				t.Errorf("imported %d, skipped %d", result.DiskGroupsImported, result.DiskGroupsSkipped)
			}
			wantThresholds(t, reg, map[int]float64{1: 90})
			var group db.DiskGroup
			if err := reg.DB.First(&group).Error; err != nil || !group.AwaitingDiskChoice {
				t.Errorf("paused = %v, error %v", group.AwaitingDiskChoice, err)
			}
		})
	}
}

func TestBackup_NewInstallation(t *testing.T) {
	envelope := splitBackup(t)
	fresh := func() *Registry {
		return NewRegistry(setupTestDB(t), newTestBus(t), &config.Config{JWTSecret: "test"})
	}

	t.Run("with the integrations", func(t *testing.T) {
		reg := fresh()
		importDisks(t, reg, envelope, ImportSections{DiskGroups: true, Integrations: true})
		wantThresholds(t, reg, map[int]float64{1: 80, 2: 70})
		groups := groupsByNumber(t, reg)
		if len(groups[1].Integrations) != 2 || len(groups[2].Integrations) != 1 || groups[2].Integrations[0].Name != "sonarr" {
			t.Errorf("wrong apps: %+v", groups)
		}
	})
	t.Run("without them", func(t *testing.T) {
		reg := fresh()
		importDisks(t, reg, envelope, diskSections)
		var groups []db.DiskGroup
		if err := reg.DB.Find(&groups).Error; err != nil {
			t.Fatal(err)
		}
		if len(groups) != 1 || !groups[0].AwaitingDiskChoice || groups[0].Mode != db.ModeDryRun {
			t.Errorf("got %+v, want one paused disk", groups)
		}
	})
}

func TestBackup_FailedRestoreChangesNothing(t *testing.T) {
	envelope := splitBackup(t)
	reg, old := mergedDisk(t)
	dbtest.Fail(t, reg.DB, dbtest.Create, "disk_group_integrations", 2)
	if _, err := reg.Backup.CommitImport(envelope, diskSections, nil); err == nil {
		t.Fatal("want an error")
	}
	wantUntouched(t, reg, old)
}

func TestBackup_RejectsInvalidDiskNumbers(t *testing.T) {
	envelope := splitBackup(t)
	envelope.DiskChoices[0].DiskNumber = 0
	reg, _ := mergedDisk(t)
	if _, err := reg.Backup.CommitImport(envelope, diskSections, nil); !errors.Is(err, ErrInvalidImport) {
		t.Errorf("got %v, want ErrInvalidImport", err)
	}
}

func TestBackup_SyncKeepsChoicesInTheSafetyBackup(t *testing.T) {
	reg, group := mergedDisk(t)
	choose(t, reg, group.ID, map[uint]int{1: 1, 2: 1, 3: 2})
	envelope := SettingsExportEnvelope{Version: 1, Integrations: []IntegrationExport{{Name: "radarr", Type: "radarr", URL: "http://localhost"}}}
	result := importDisks(t, reg, envelope, ImportSections{Integrations: true, Mode: backup.ImportModeSync})
	if result.PreImportSnapshot == nil || len(result.PreImportSnapshot.DiskChoices) != 3 {
		t.Errorf("safety backup = %+v, want the three choices", result.PreImportSnapshot)
	}
}

func TestBackup_PreviewDisks(t *testing.T) {
	envelope := splitBackup(t)
	actions := func(reg *Registry, sections ImportSections) map[string]string {
		t.Helper()
		preview, err := reg.Backup.PreviewImport(envelope, sections)
		if err != nil {
			t.Fatal(err)
		}
		got := make(map[string]string)
		for _, r := range preview.DiskGroups {
			got[r.Name] = r.Action
			if r.Name == "/media" && r.Action == "update" {
				last := r.Changes[len(r.Changes)-1]
				if last.OldValue != "radarr, radarr-4k, sonarr" || last.NewValue != "radarr, radarr-4k" {
					t.Errorf("change of apps = %+v", last)
				}
			}
		}
		return got
	}
	want := func(got map[string]string, first, second string) {
		t.Helper()
		if len(got) != 2 || got["/media"] != first || got["/media (disk 2)"] != second {
			t.Errorf("got %v, want %s and %s", got, first, second)
		}
	}

	reg, _ := mergedDisk(t)
	want(actions(reg, diskSections), "update", "create")
	importDisks(t, reg, envelope, diskSections)
	want(actions(reg, diskSections), "unchanged", "unchanged")

	fresh := NewRegistry(setupTestDB(t), newTestBus(t), &config.Config{JWTSecret: "test"})
	want(actions(fresh, diskSections), "skipped", "skipped")
	want(actions(fresh, ImportSections{DiskGroups: true, Integrations: true}), "create", "create")
}
