package services

import (
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"gorm.io/gorm"

	"capacitarr/internal/config"
	"capacitarr/internal/db"
	"capacitarr/internal/db/dbtest"
	"capacitarr/internal/integrations"
)

// mergedDisk is a disk group in approval mode that Radarr (1), a second Radarr (2),
// and Sonarr (3) share, with items of each kind in its queues. It is paused.
func mergedDisk(t *testing.T) (*Registry, db.DiskGroup) {
	t.Helper()
	database := setupTestDB(t)
	reg := NewRegistry(database, newTestBus(t), &config.Config{JWTSecret: "test"})
	override := int64(5000)
	group := db.DiskGroup{
		MountPath: "/media", TotalBytes: 1000, UsedBytes: 900, TotalBytesOverride: &override,
		ThresholdPct: 90, TargetPct: 60, Mode: db.ModeApproval, AwaitingDiskChoice: true,
	}
	mustCreate(t, database, &group)
	snoozed := time.Now().UTC().Add(time.Hour)
	for id, name := range map[uint]string{1: "radarr", 2: "radarr-4k", 3: "sonarr"} {
		mustCreate(t, database, &db.IntegrationConfig{ID: id, Type: "radarr", Name: name, URL: "http://localhost", APIKey: "key", Enabled: true})
		mustCreate(t, database, &db.DiskGroupIntegration{DiskGroupID: group.ID, IntegrationID: id})
		for externalID, item := range map[string]db.ApprovalQueueItem{
			"engine":        {Status: db.StatusPending},
			"approved":      {Status: db.StatusApproved},
			"snooze":        {Status: db.StatusRejected, SnoozedUntil: &snoozed},
			"user":          {Status: db.StatusPending, UserInitiated: true},
			"user-approved": {Status: db.StatusApproved, UserInitiated: true},
		} {
			item.MediaName, item.MediaType, item.ExternalID, item.IntegrationID, item.DiskGroupID = "Serenity", "movie", externalID, id, &group.ID
			mustCreate(t, database, &item)
		}
		mustCreate(t, database, &db.SunsetQueueItem{
			MediaName: "Serenity", MediaType: "movie", IntegrationID: id, ExternalID: "hold", DiskGroupID: group.ID, DeletionDate: snoozed,
		})
	}
	return reg, group
}

func mustCreate(t *testing.T, database *gorm.DB, row any) {
	t.Helper()
	if err := database.Create(row).Error; err != nil {
		t.Fatalf("create %T: %v", row, err)
	}
}

// groupsByNumber also checks that no group is paused.
func groupsByNumber(t *testing.T, reg *Registry) map[int]DiskGroupWithIntegrations {
	t.Helper()
	groups, err := reg.DiskGroup.ListWithIntegrations()
	if err != nil {
		t.Fatal(err)
	}
	byNumber := make(map[int]DiskGroupWithIntegrations)
	for _, g := range groups {
		byNumber[g.DiskNumber] = g
		if g.AwaitingDiskChoice {
			t.Errorf("disk %d is still paused", g.DiskNumber)
		}
	}
	return byNumber
}

func wantApps(t *testing.T, g DiskGroupWithIntegrations, want ...uint) {
	t.Helper()
	got := make([]uint, 0, len(g.Integrations))
	for _, i := range g.Integrations {
		got = append(got, i.ID)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("disk %d has apps %v, want %v", g.DiskNumber, got, want)
	}
}

// queued returns the approval items of an integration in a group, and their status.
func queued(t *testing.T, reg *Registry, integrationID, groupID uint) map[string]string {
	t.Helper()
	var rows []db.ApprovalQueueItem
	if err := reg.DB.Where("integration_id = ? AND disk_group_id = ?", integrationID, groupID).Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	got := make(map[string]string)
	for _, r := range rows {
		got[r.ExternalID] = r.Status
	}
	return got
}

var keptItems = map[string]string{"snooze": db.StatusRejected, "user": db.StatusPending, "user-approved": db.StatusPending}

func TestChooseDisks_SplitsAGroup(t *testing.T) {
	reg, old := mergedDisk(t)
	if err := reg.DiskGroup.ChooseDisks(old.ID, map[uint]int{1: 1, 2: 1, 3: 2}); err != nil {
		t.Fatal(err)
	}

	groups := groupsByNumber(t, reg)
	if len(groups) != 2 || groups[1].ID != old.ID {
		t.Fatalf("groups = %+v, want disk 1 to stay and a new disk 2", groups)
	}
	wantApps(t, groups[1], 1, 2)
	wantApps(t, groups[2], 3)
	for number, g := range groups {
		if g.Mode != db.ModeDryRun || g.ThresholdPct != 90 || g.TargetPct != 60 || g.TotalBytesOverride != nil {
			t.Errorf("disk %d = %+v, want dry-run, the old thresholds, and no custom size", number, g.DiskGroup)
		}
	}
	for id, groupID := range map[uint]uint{1: groups[1].ID, 2: groups[1].ID, 3: groups[2].ID} {
		if got := queued(t, reg, id, groupID); !maps.Equal(got, keptItems) {
			t.Errorf("items of integration %d = %v, want %v", id, got, keptItems)
		}
	}
	// A snooze that stayed behind would no longer protect its item.
	if keys, err := reg.Approval.ListSnoozedKeys(groups[2].ID); err != nil || !keys[db.ItemKey(3, "snooze")] {
		t.Errorf("snoozes on disk 2 = %v (error %v), want Sonarr's", keys, err)
	}
	if holds, err := reg.Sunset.ListAll(); err != nil || len(holds) != 0 {
		t.Errorf("sunset holds = %+v (error %v), want none", holds, err)
	}
}

func TestChooseDisks_ConfirmingChangesNothingElse(t *testing.T) {
	reg, old := mergedDisk(t)
	// All on one disk is the same answer, whichever number it has.
	if err := reg.DiskGroup.ChooseDisks(old.ID, map[uint]int{1: 2, 2: 2, 3: 2}); err != nil {
		t.Fatal(err)
	}
	groups := groupsByNumber(t, reg)
	if g := groups[1]; len(groups) != 1 || g.ID != old.ID || g.Mode != db.ModeApproval || g.TotalBytesOverride == nil {
		t.Errorf("groups = %+v, want the old one with its settings", groups)
	}
	if got := queued(t, reg, 3, old.ID); len(got) != 5 {
		t.Errorf("items = %v, want all 5", got)
	}
	if holds, err := reg.Sunset.ListAll(); err != nil || len(holds) != 3 {
		t.Errorf("%d sunset holds (error %v), want 3", len(holds), err)
	}
	users, err := reg.DiskGroup.ListDiskUsers(old.ID)
	if err != nil || len(users) != 3 {
		t.Fatalf("users = %+v, %v", users, err)
	}
	for _, u := range users {
		if !u.Confirmed || u.DiskNumber != 1 {
			t.Errorf("%+v, want disk 1, confirmed", u)
		}
	}
}

func TestChooseDisks_MergesGroupsAgain(t *testing.T) {
	reg, old := mergedDisk(t)
	if err := reg.DiskGroup.ChooseDisks(old.ID, map[uint]int{1: 1, 2: 1, 3: 2}); err != nil {
		t.Fatal(err)
	}
	second := groupsByNumber(t, reg)[2]
	if err := reg.DiskGroup.ChooseDisks(second.ID, map[uint]int{1: 1, 2: 1, 3: 1}); err != nil {
		t.Fatal(err)
	}
	groups := groupsByNumber(t, reg)
	if len(groups) != 1 {
		t.Fatalf("groups = %+v, want only disk 1", groups)
	}
	wantApps(t, groups[1], 1, 2, 3)
	if got := queued(t, reg, 3, old.ID); !maps.Equal(got, keptItems) {
		t.Errorf("items = %v, want %v", got, keptItems)
	}
}

// Only the disk that gets the new app changes. The other one keeps cleaning up.
func TestChooseDisks_AddsANewApp(t *testing.T) {
	reg, old := mergedDisk(t)
	if err := reg.DiskGroup.ChooseDisks(old.ID, map[uint]int{1: 1, 2: 1, 3: 2}); err != nil {
		t.Fatal(err)
	}
	if err := reg.DB.Model(&db.DiskGroup{}).Where("1 = 1").Update("mode", db.ModeAuto).Error; err != nil {
		t.Fatal(err)
	}
	mustCreate(t, reg.DB, &db.IntegrationConfig{ID: 4, Type: "lidarr", Name: "lidarr", URL: "http://localhost", APIKey: "key", Enabled: true})

	ch := reg.Bus.Subscribe()
	defer reg.Bus.Unsubscribe(ch)
	for range 2 {
		if err := reg.DiskGroup.RequestDiskFor("/media", 4); err != nil {
			t.Fatal(err)
		}
	}
	asked := 0
	for len(ch) > 0 {
		if e := <-ch; e.EventType() == "disk_choice_needed" {
			asked++
		}
	}
	if asked != 1 {
		t.Errorf("the user was asked %d times, want once", asked)
	}
	users, err := reg.DiskGroup.ListDiskUsers(old.ID)
	if err != nil || len(users) != 4 || users[3].DiskNumber != 0 || users[3].Confirmed {
		t.Fatalf("users = %+v (error %v), want the new app without a disk", users, err)
	}

	if err := reg.DiskGroup.ChooseDisks(old.ID, map[uint]int{1: 1, 2: 1, 3: 2, 4: 2}); err != nil {
		t.Fatal(err)
	}
	groups := groupsByNumber(t, reg)
	wantApps(t, groups[2], 3, 4)
	if groups[1].Mode != db.ModeAuto || groups[2].Mode != db.ModeDryRun {
		t.Errorf("modes = %s and %s, want only disk 2 reset", groups[1].Mode, groups[2].Mode)
	}
}

func TestChooseDisks_RejectsIncompleteAnswers(t *testing.T) {
	reg, old := mergedDisk(t)
	for name, disks := range map[string]map[uint]int{
		"nothing":        nil,
		"missing app":    {1: 1, 2: 1},
		"unknown app":    {1: 1, 2: 1, 99: 2},
		"disk 0":         {1: 1, 2: 1, 3: 0},
		"too many disks": {1: 1, 2: 1, 3: 4},
	} {
		if err := reg.DiskGroup.ChooseDisks(old.ID, disks); !errors.Is(err, ErrInvalidDiskChoice) {
			t.Errorf("%s: error = %v, want ErrInvalidDiskChoice", name, err)
		}
	}
	if err := reg.DiskGroup.ChooseDisks(99, map[uint]int{1: 1}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown group: error = %v, want ErrNotFound", err)
	}
	wantUntouched(t, reg, old)
}

func TestChooseDisks_FailedSaveChangesNothing(t *testing.T) {
	reg, old := mergedDisk(t)
	restore := dbtest.Fail(t, reg.DB, dbtest.Create, "disk_choices", 0)
	if err := reg.DiskGroup.ChooseDisks(old.ID, map[uint]int{1: 1, 2: 1, 3: 2}); !errors.Is(err, dbtest.ErrInjected) {
		t.Fatalf("error = %v, want the injected one", err)
	}
	restore()
	wantUntouched(t, reg, old)
}

func wantUntouched(t *testing.T, reg *Registry, old db.DiskGroup) {
	t.Helper()
	groups, err := reg.DiskGroup.List()
	if err != nil || len(groups) != 1 || groups[0].Mode != old.Mode || !groups[0].AwaitingDiskChoice {
		t.Errorf("groups = %+v (error %v), want the old one, still paused", groups, err)
	}
	if got := queued(t, reg, 3, old.ID); len(got) != 5 {
		t.Errorf("items = %v, want all 5", got)
	}
}

// An engine run can detect different numbers with choices that it read before the
// user answered. It must not pause the group again.
func TestRequestDiskChoice_AfterTheAnswer(t *testing.T) {
	reg, old := mergedDisk(t)
	if err := reg.DiskGroup.ChooseDisks(old.ID, map[uint]int{1: 1, 2: 1, 3: 1}); err != nil {
		t.Fatal(err)
	}
	readings := map[uint]integrations.DiskSpace{1: {TotalBytes: 1000}, 3: {TotalBytes: 500}}
	if err := reg.DiskGroup.RequestDiskChoice(&old, readings); err != nil {
		t.Fatal(err)
	}
	groupsByNumber(t, reg) // Fails if a group is paused
}

func TestListWithIntegrations_ShowsAppsWithoutADisk(t *testing.T) {
	reg, old := mergedDisk(t)
	mustCreate(t, reg.DB, &db.DiskGroup{MountPath: "/other"})
	undecided := func() map[string]int {
		t.Helper()
		groups, err := reg.DiskGroup.ListWithIntegrations()
		if err != nil {
			t.Fatal(err)
		}
		got := make(map[string]int)
		for _, g := range groups {
			got[g.DiskID().String()] = len(g.Undecided)
		}
		return got
	}
	if err := reg.DiskGroup.RequestDiskFor("/media", 3); err != nil {
		t.Fatal(err)
	}
	if got := undecided(); !maps.Equal(got, map[string]int{"/media": 0, "/other": 0}) {
		t.Errorf("with one disk: %v, want none", got)
	}

	if err := reg.DiskGroup.ChooseDisks(old.ID, map[uint]int{1: 1, 2: 1, 3: 2}); err != nil {
		t.Fatal(err)
	}
	mustCreate(t, reg.DB, &db.IntegrationConfig{ID: 4, Type: "lidarr", Name: "lidarr", URL: "http://localhost", APIKey: "key"})
	if err := reg.DiskGroup.RequestDiskFor("/media", 4); err != nil {
		t.Fatal(err)
	}
	if got := undecided(); !maps.Equal(got, map[string]int{"/media": 1, "/media (disk 2)": 1, "/other": 0}) {
		t.Errorf("with a new app: %v", got)
	}

	// Disks at one path follow each other, although /other is older than disk 2.
	groups, err := reg.DiskGroup.List()
	if err != nil {
		t.Fatal(err)
	}
	if groups[1].DiskNumber != 2 {
		t.Errorf("the second group is %s, want disk 2", groups[1].DiskID())
	}
}
