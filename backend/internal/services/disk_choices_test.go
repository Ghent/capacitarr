package services

import (
	"maps"
	"testing"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
)

func TestDiskChoices(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewDiskGroupService(database, bus)
	for id, kind := range map[uint]string{1: "radarr", 2: "radarr", 3: "sonarr"} {
		if err := database.Create(&db.IntegrationConfig{ID: id, Type: kind, Name: kind, URL: "http://localhost", APIKey: "key", Enabled: true}).Error; err != nil {
			t.Fatal(err)
		}
	}
	want := func(step string, disks map[uint]int) {
		t.Helper()
		got, err := svc.DiskChoices()
		if err != nil || !maps.Equal(got["/media"], disks) {
			t.Errorf("%s: choices = %v (error %v), want %v", step, got["/media"], err, disks)
		}
	}
	want("before any choice", nil)

	if err := saveDiskChoices(database, "/media", map[uint]int{1: 1, 2: 1, 3: 2}); err != nil {
		t.Fatal(err)
	}
	want("first answer", map[uint]int{1: 1, 2: 1, 3: 2})

	// Integrations that are not mentioned may be offline.
	if err := saveDiskChoices(database, "/media", map[uint]int{2: 3}); err != nil {
		t.Fatal(err)
	}
	if err := saveDiskChoices(database, "/backup", map[uint]int{1: 2}); err != nil {
		t.Fatal(err)
	}
	want("changed answer", map[uint]int{1: 1, 2: 3, 3: 2})

	for name, disks := range map[string]map[uint]int{"disk 0": {1: 0}, "unknown integration": {99: 1}} {
		if err := saveDiskChoices(database, "/media", disks); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}

	// Removing every disk group is what happens after all apps were gone for long.
	if err := database.Create(&db.DiskGroup{MountPath: "/media"}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RemoveAll(); err != nil {
		t.Fatal(err)
	}
	want("after the disk groups are gone", map[uint]int{1: 1, 2: 3, 3: 2})

	if err := database.Delete(&db.IntegrationConfig{}, 3).Error; err != nil {
		t.Fatal(err)
	}
	want("after an integration is deleted", map[uint]int{1: 1, 2: 3})
}

// Two apps on different disks at one path, and a third that has not been asked.
func splitDisks(t *testing.T) (svc *DiskGroupService, radarr, sonarr, unknown uint) {
	t.Helper()
	database := setupTestDB(t)
	svc = NewDiskGroupService(database, newTestBus(t))
	radarr, sonarr, unknown = *seedTestIntegration(t, database), *seedTestIntegration(t, database), *seedTestIntegration(t, database)
	if err := saveDiskChoices(database, "/media", map[uint]int{radarr: 1, sonarr: 2}); err != nil {
		t.Fatal(err)
	}
	return svc, radarr, sonarr, unknown
}

func TestDiskGroupService_DisksAtOnePath(t *testing.T) {
	svc, radarr, sonarr, unknown := splitDisks(t)
	svc.SetSettingsReader(&mockSettingsReaderForDiskGroup{mode: db.ModeAuto})
	svc.SetItemPathSource(itemPathsByID{"item": "/media/Firefly"})

	first, err := svc.Upsert(integrations.DiskSpace{Path: "/media", TotalBytes: 1000, FreeBytes: 100}, 1)
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.Upsert(integrations.DiskSpace{Path: "/media", TotalBytes: 800, FreeBytes: 700}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID || first.UsedBytes != 900 || second.UsedBytes != 100 {
		t.Errorf("disks were mixed up: %+v and %+v", first, second)
	}
	if first.Mode != db.ModeAuto || second.Mode != db.ModeDryRun {
		t.Errorf("modes = %s and %s, want the default and dry-run", first.Mode, second.Mode)
	}
	for id, groupID := range map[uint]uint{radarr: first.ID, sonarr: second.ID} {
		if err := svc.SyncIntegrationLinks(groupID, []uint{id}); err != nil {
			t.Fatal(err)
		}
		if got, err := svc.ResolveForItem(id, "item"); err != nil || got == nil || got.ID != groupID {
			t.Errorf("item of integration %d is on %+v (error %v), want group %d", id, got, err, groupID)
		}
	}
	// No group is linked, so nothing says which mode applies.
	if got, err := svc.ResolveForItem(unknown, "item"); err != nil || got != nil {
		t.Errorf("item of an unknown disk is on %+v (error %v), want none", got, err)
	}

	// One disk going offline must not hide behind the other.
	if stale, err := svc.ReconcileActiveDisks(map[db.DiskID]bool{first.DiskID(): true}); err != nil || stale != 1 {
		t.Errorf("stale = %d (error %v), want 1", stale, err)
	}
	if got, err := svc.GetByID(second.ID); err != nil || got.StaleSince == nil {
		t.Errorf("disk 2 = %+v (error %v), want it stale", got, err)
	}
}

func TestIntegrationService_SaveDisksUsesTheChosenDisk(t *testing.T) {
	groups, radarr, sonarr, unknown := splitDisks(t)
	svc := NewIntegrationService(groups.db, newTestBus(t))
	svc.SetDiskGroupService(groups)
	for id, used := range map[uint]int64{radarr: 900, sonarr: 100, unknown: 500} {
		if err := svc.saveDisks(id, []integrations.DiskSpace{{Path: "/media", TotalBytes: 1000, FreeBytes: 1000 - used}}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := groups.List()
	if err != nil {
		t.Fatal(err)
	}
	got := map[int]int64{}
	for _, g := range list {
		got[g.DiskNumber] = g.UsedBytes
	}
	if want := map[int]int64{1: 900, 2: 100}; !maps.Equal(got, want) {
		t.Errorf("used bytes by disk = %v, want %v", got, want)
	}
}

func TestNeedsDiskChoice(t *testing.T) {
	const radarr, sonarr, lidarr = 1, 2, 3
	disk := db.DiskID{MountPath: "/media", Number: 1}
	space := func(total, free int64) integrations.DiskSpace {
		return integrations.DiskSpace{Path: "/media", TotalBytes: total, FreeBytes: free}
	}
	type readings = map[uint]integrations.DiskSpace
	for name, tt := range map[string]struct {
		readings readings
		choices  map[uint]int
		want     bool
	}{
		"one app":                    {readings{radarr: space(1000, 100)}, nil, false},
		"same numbers":               {readings{radarr: space(1000, 100), sonarr: space(1000, 100)}, nil, false},
		"exactly 1% apart":           {readings{radarr: space(1000, 100), sonarr: space(1000, 110)}, nil, false},
		"free space differs":         {readings{radarr: space(1000, 100), sonarr: space(1000, 111)}, nil, true},
		"size differs":               {readings{radarr: space(1000, 100), sonarr: space(980, 100)}, nil, true},
		"unknown size":               {readings{radarr: space(1000, 100), sonarr: space(0, 0)}, nil, false},
		"third app differs":          {readings{radarr: space(1000, 100), sonarr: space(1000, 100), lidarr: space(500, 100)}, nil, true},
		"confirmed":                  {readings{radarr: space(1000, 100), sonarr: space(500, 100)}, map[uint]int{radarr: 1, sonarr: 1}, false},
		"new app after confirmation": {readings{radarr: space(1000, 100), sonarr: space(500, 100), lidarr: space(500, 100)}, map[uint]int{radarr: 1, sonarr: 1}, true},
		"new app with same numbers":  {readings{radarr: space(1000, 100), lidarr: space(1000, 100)}, map[uint]int{radarr: 1}, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := NeedsDiskChoice(disk, tt.readings, db.DiskChoices{"/media": tt.choices}); got != tt.want {
				t.Errorf("NeedsDiskChoice = %v, want %v", got, tt.want)
			}
		})
	}
}

// Expired holds of a paused group must wait, because the item may not be on the
// disk that was full.
func TestGetExpired_SkipsPausedGroups(t *testing.T) {
	database, _, svc := setupSunsetTest(t)
	paused := db.DiskGroup{MountPath: "/paused", AwaitingDiskChoice: true}
	if err := database.Create(&paused).Error; err != nil {
		t.Fatal(err)
	}
	for title, groupID := range map[string]uint{"Serenity": 1, "Firefly": paused.ID} {
		if err := database.Create(&db.SunsetQueueItem{
			MediaName: title, MediaType: "movie", IntegrationID: 1, ExternalID: title,
			DiskGroupID: groupID, Trigger: db.TriggerEngine, DeletionDate: time.Now().UTC().AddDate(0, 0, -1),
		}).Error; err != nil {
			t.Fatal(err)
		}
	}

	if due, err := svc.GetExpired(); err != nil || len(due) != 1 || due[0].MediaName != "Serenity" {
		t.Errorf("due while paused = %+v (error %v), want only Serenity", due, err)
	}
	if err := database.Model(&paused).Update("awaiting_disk_choice", false).Error; err != nil {
		t.Fatal(err)
	}
	if due, err := svc.GetExpired(); err != nil || len(due) != 2 {
		t.Errorf("due after the pause = %+v (error %v), want both", due, err)
	}
}
