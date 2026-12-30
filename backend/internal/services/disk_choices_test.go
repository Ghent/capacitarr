package services

import (
	"maps"
	"testing"

	"capacitarr/internal/db"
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
