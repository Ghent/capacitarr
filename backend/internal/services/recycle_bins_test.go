package services

import (
	"slices"
	"testing"

	"capacitarr/internal/db"
)

// Every run reports the bins, but the user only needs to hear about a change.
func TestSetRecycleBins_ReportsChangesOnce(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewDiskGroupService(database, bus)
	group := db.DiskGroup{MountPath: "/media", TotalBytes: 1000, UsedBytes: 900, ThresholdPct: 85, TargetPct: 75, Mode: db.ModeAuto}
	if err := database.Create(&group).Error; err != nil {
		t.Fatal(err)
	}
	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	radarr := db.RecycleBin{IntegrationID: 1, Name: "Radarr"}
	unknown := db.RecycleBin{IntegrationID: 1, Name: "Radarr", Unknown: true}
	sonarr := db.RecycleBin{IntegrationID: 2, Name: "Sonarr"}
	const on, resumed = "recycle_bin_on", "disk_group_resumed"
	for _, step := range []struct {
		name string
		bins []db.RecycleBin
		want []string
	}{
		{"never had one", nil, nil},
		{"turned on", []db.RecycleBin{radarr}, []string{on}},
		{"still on", []db.RecycleBin{radarr}, nil},
		{"cannot be read", []db.RecycleBin{unknown}, []string{on}},
		{"another app too", []db.RecycleBin{radarr, sonarr}, []string{on}},
		{"turned off", nil, []string{resumed}},
		{"still off", nil, nil},
	} {
		svc.SetRecycleBins(&group, step.bins)
		var got []string
		for len(ch) > 0 {
			got = append(got, (<-ch).EventType())
		}
		if !slices.Equal(got, step.want) {
			t.Errorf("%s: events = %v, want %v", step.name, got, step.want)
		}
		loaded, err := svc.GetByID(group.ID)
		if err != nil || loaded.Paused() != (len(step.bins) > 0) || group.Paused() != loaded.Paused() {
			t.Errorf("%s: loaded group = %+v (error %v), given group paused = %v", step.name, loaded, err, group.Paused())
		}
	}
}

// One reason for a pause may end while another remains. Cleanup does not continue then.
func TestSetRecycleBins_OtherPausesRemain(t *testing.T) {
	database := setupTestDB(t)
	bus := newTestBus(t)
	svc := NewDiskGroupService(database, bus)
	group := db.DiskGroup{MountPath: "/media", TotalBytes: 1000, UsedBytes: 900, ThresholdPct: 85, TargetPct: 75, Mode: db.ModeAuto}
	if err := database.Create(&group).Error; err != nil {
		t.Fatal(err)
	}
	svc.PauseForStuckDeletion(db.StuckDeletion{DiskGroupID: group.ID, IntegrationID: 1, ExternalID: "1", MediaName: "Serenity"})
	svc.SetRecycleBins(&group, []db.RecycleBin{{IntegrationID: 1, Name: "Radarr"}})
	ch := bus.Subscribe()
	defer bus.Unsubscribe(ch)

	if err := svc.ResumeCleanup(group.ID); err != nil {
		t.Fatal(err)
	}
	if len(ch) != 0 {
		t.Errorf("published %s although the recycle bin is still on", (<-ch).EventType())
	}
	svc.SetRecycleBins(&group, nil)
	if len(ch) != 1 || (<-ch).EventType() != "disk_group_resumed" {
		t.Error("the end of the last pause was not published")
	}
}
