package poller

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"capacitarr/internal/db"
	"capacitarr/internal/db/dbtest"
	"capacitarr/internal/engine"
	"capacitarr/internal/services"
	"capacitarr/internal/services/approval"
	"capacitarr/internal/testlab"
	"capacitarr/internal/testlab/labtest"
)

// setupLab connects Capacitarr to every service of a predefined lab, over HTTP and
// with live deletions. New disk groups get the given mode.
func setupLab(t *testing.T, scenarioName, mode string) (*Poller, *services.Registry, *testlab.Lab) {
	t.Helper()
	scenario, err := testlab.FindScenario(scenarioName)
	if err != nil {
		t.Fatal(err)
	}
	lab := scenario.Build()
	p, reg := connectLab(t, lab, mode)
	return p, reg, lab
}

// connectLab is setupLab for a lab that is not predefined.
func connectLab(t *testing.T, lab *testlab.Lab, mode string) (*Poller, *services.Registry) {
	t.Helper()
	url := labtest.Start(t, lab)

	database, reg := setupPollerTestDB(t)
	if err := database.Model(&db.PreferenceSet{}).Where("id = 1").Updates(map[string]any{
		"default_disk_group_mode": mode,
		"deletions_enabled":       true,
	}).Error; err != nil {
		t.Fatalf("set preferences: %v", err)
	}
	factors := engine.DefaultFactors()
	weights := make([]db.FactorDefault, 0, len(factors))
	for _, f := range factors {
		weights = append(weights, db.FactorDefault{Key: f.Key(), DefaultWeight: f.DefaultWeight()})
	}
	db.SeedFactorWeights(database, weights)

	for _, entry := range lab.Entries() {
		if _, err := reg.Integration.Create(db.IntegrationConfig{
			Type: entry.Type(), Name: entry.Name, URL: url + entry.Path(), APIKey: testlab.APIKey, Enabled: true,
		}); err != nil {
			t.Fatalf("create integration %s: %v", entry.Name, err)
		}
	}

	reg.Deletion.SetTestPace(rate.NewLimiter(rate.Inf, 1), 0)
	reg.Deletion.Start()
	t.Cleanup(reg.Deletion.Stop)
	return New(reg), reg
}

// onlyDiskGroup polls and returns the one disk group that exists afterwards.
func onlyDiskGroup(t *testing.T, p *Poller, reg *services.Registry) db.DiskGroup {
	t.Helper()
	p.poll()
	groups, err := reg.DiskGroup.List()
	if err != nil || len(groups) != 1 {
		t.Fatalf("disk groups = %+v (error %v), want 1", groups, err)
	}
	return groups[0]
}

func TestLab_AutoModeFreesASharedDiskToItsTarget(t *testing.T) {
	for _, scenario := range []string{"shared-disk", "nested-shared-disk"} {
		t.Run(scenario, func(t *testing.T) {
			p, reg, lab := setupLab(t, scenario, db.ModeAuto)
			before := onlyDiskGroup(t, p, reg)
			needed := before.UsedBytes - int64(float64(before.TotalBytes)*before.TargetPct/100)

			// The deletion worker runs in the background.
			deadline := time.Now().Add(10 * time.Second)
			var freed int64
			for freed < needed && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
				freed = before.UsedBytes - usedOnLab(t, reg)
			}
			if freed < needed {
				t.Fatalf("freed %d GB, want at least %d GB", freed/testlab.GB, needed/testlab.GB)
			}

			// Below the threshold, another run must not delete anything.
			changes := len(lab.Requests(testlab.Changes))
			onlyDiskGroup(t, p, reg)
			time.Sleep(200 * time.Millisecond)
			if got := len(lab.Requests(testlab.Changes)); got != changes {
				t.Errorf("a run below the threshold sent %d more deletions", got-changes)
			}
		})
	}
}

// setUpSunset gives the only disk of a sunset lab the thresholds that `make lab:up` uses.
func setUpSunset(t *testing.T, p *Poller, reg *services.Registry) db.DiskGroup {
	t.Helper()
	group := onlyDiskGroup(t, p, reg) // Does nothing else without a sunset threshold
	sunsetPct := group.TargetPct - 15
	if _, err := reg.DiskGroup.UpdateThresholds(group.ID, group.ThresholdPct, group.TargetPct, nil, db.ModeSunset, &sunsetPct); err != nil {
		t.Fatal(err)
	}
	return group
}

// waitForEmptyQueue waits until every queued deletion has finished.
func waitForEmptyQueue(t *testing.T, reg *services.Registry) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for reg.Deletion.QueueLen() > 0 || reg.Deletion.CurrentlyDeleting() != "" {
		if time.Now().After(deadline) {
			t.Fatal("the deletion queue did not finish")
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
}

// Runs that start before the first deletion still see the old disk usage. They must
// not free the same space again (#177).
func TestLab_RepeatedRunsFreeTheSpaceOnce(t *testing.T) {
	for _, mode := range []string{db.ModeAuto, db.ModeSunset} {
		for _, runs := range []int{1, 3} {
			t.Run(fmt.Sprintf("%s, %d runs", mode, runs), func(t *testing.T) {
				p, reg, lab := setupLab(t, "shared-disk", mode)
				reg.Deletion.SetTestPace(rate.NewLimiter(rate.Inf, 1), time.Second)
				if mode == db.ModeSunset {
					setUpSunset(t, p, reg)
				}
				for range runs {
					p.poll()
				}
				if len(lab.Requests(testlab.Changes)) != 0 || reg.Deletion.QueueLen() == 0 {
					t.Fatal("the runs did not all happen before the first deletion, so this test proves nothing")
				}
				waitForEmptyQueue(t, reg)

				// The largest item is 110 GB, so more than that below the target of
				// 750 GB means that an item was deleted without need.
				if left := usedOnLab(t, reg) / testlab.GB; left > 750 || left <= 640 {
					t.Errorf("%d GB left in use, want just under 750", left)
				}
			})
		}
	}
}

// usedOnLab asks the fake services for the used space, as Capacitarr sees it.
func usedOnLab(t *testing.T, reg *services.Registry) int64 {
	t.Helper()
	clients, err := reg.Integration.BuildIntegrationRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, reporter := range clients.DiskReporters() {
		disks, err := reporter.GetDiskSpace()
		if err != nil || len(disks) != 1 {
			t.Fatalf("GetDiskSpace = %v, %v", disks, err)
		}
		return disks[0].TotalBytes - disks[0].FreeBytes
	}
	t.Fatal("no disk reporters")
	return 0
}

func TestLab_OtherModesDoNotDelete(t *testing.T) {
	for _, mode := range []string{db.ModeDryRun, db.ModeApproval} {
		t.Run(mode, func(t *testing.T) {
			p, reg, lab := setupLab(t, "shared-disk", mode)
			onlyDiskGroup(t, p, reg)
			time.Sleep(200 * time.Millisecond) // Time for the deletion worker to act
			if changes := lab.Requests(testlab.Changes); len(changes) != 0 {
				t.Errorf("%s mode sent %+v", mode, changes)
			}
		})
	}
}

// Changing the mode cancels the queued jobs, which stay in the queue until its
// delay ends. The next run must still queue deletions for the same items.
func TestLab_ModeChangeWhileItemsAreQueued(t *testing.T) {
	p, reg, lab := setupLab(t, "shared-disk", db.ModeDryRun)
	reg.Deletion.SetTestPace(rate.NewLimiter(rate.Inf, 1), time.Second)
	group := onlyDiskGroup(t, p, reg)
	if reg.Deletion.QueueLen() == 0 {
		t.Fatal("the dry run queued nothing, so this test proves nothing")
	}

	if _, err := reg.DiskGroup.UpdateThresholds(group.ID, group.ThresholdPct, group.TargetPct, nil, db.ModeAuto, nil); err != nil {
		t.Fatalf("switch to auto: %v", err)
	}
	p.poll()

	deadline := time.Now().Add(10 * time.Second)
	for len(lab.Requests(testlab.Changes)) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if len(lab.Requests(testlab.Changes)) == 0 {
		t.Error("the run after the mode change deleted nothing")
	}
}

// Apps that report the same path but different numbers may be on different disks
// (#147). So may an app whose disk size is unknown (#249). Deleting from the wrong one
// frees nothing on the full one, so nothing may be deleted until the user says which
// apps share a disk.
func TestLab_DisagreeingAppsAreNotCleanedUp(t *testing.T) {
	for _, scenario := range []string{
		"different-disks", "equal-size-disks", "three-apps", "nested-paths", "unknown-disk-size", "unlisted-disk",
	} {
		t.Run(scenario, func(t *testing.T) {
			p, reg, lab := setupLab(t, scenario, db.ModeAuto)
			// A response is only sent once its observer returns. Sonarr's nearly empty
			// disk then arrives last, so the result does not depend on which app is faster.
			lab.Observe(func(r testlab.Request) {
				if r.Service == "sonarr" && strings.HasSuffix(r.URI, "/diskspace") {
					time.Sleep(100 * time.Millisecond)
				}
			})

			p.poll()

			groups, err := reg.DiskGroup.List()
			if err != nil || len(groups) == 0 {
				t.Fatalf("disk groups = %+v (error %v), want at least 1", groups, err)
			}
			if !groups[0].AwaitingDiskChoice {
				t.Error("the user is not asked which disk the apps use")
			}
			time.Sleep(200 * time.Millisecond) // Time for the deletion worker to act
			for _, r := range lab.Requests(testlab.Changes) {
				t.Errorf("deleted from %s: %s %s %s", r.Service, r.Method, r.URI, r.Body)
			}
		})
	}
}

// chooseDisks answers which disk each app uses at a mount path.
func chooseDisks(t *testing.T, reg *services.Registry, mountPath string, disks map[string]int) {
	t.Helper()
	configs, err := reg.Integration.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range configs {
		if number, ok := disks[c.Name]; ok {
			if err := reg.DB.Create(&db.DiskChoice{MountPath: mountPath, IntegrationID: c.ID, DiskNumber: number}).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
}

// Once the user chose the disks, each one is measured on its own, and only its own
// apps lose media. Apps that share a disk free the space once, not once each.
func TestLab_ChosenDisksAreCleanedUpSeparately(t *testing.T) {
	for scenario, disks := range map[string]map[string]int{
		"different-disks":  {"radarr": 1, "sonarr": 2},
		"equal-size-disks": {"radarr": 1, "sonarr": 2},
		"three-apps":       {"radarr": 1, "radarr-4k": 1, "sonarr": 2},
		"nested-paths":     {"radarr": 1, "sonarr": 2},
	} {
		t.Run(scenario, func(t *testing.T) {
			p, reg, lab := setupLab(t, scenario, db.ModeAuto)
			mountPath := "/media"
			if scenario == "nested-paths" {
				mountPath = "/data/media"
			}
			chooseDisks(t, reg, mountPath, disks)

			p.poll()
			groups, err := reg.DiskGroup.List()
			if err != nil || len(groups) != 2 {
				t.Fatalf("disk groups = %+v (error %v), want 2", groups, err)
			}
			used := map[int]int64{}
			for _, g := range groups {
				used[g.DiskNumber] = g.UsedBytes / testlab.GB
				// Prove that disk 2 is spared for its usage, not for its mode.
				if err := reg.DB.Model(&g).Update("mode", db.ModeAuto).Error; err != nil {
					t.Fatal(err)
				}
			}
			if used[1] != 900 || used[2] != 200 {
				t.Errorf("used GB by disk = %v, want 900 and 200", used)
			}

			// Let the deletions finish, then check that later runs find nothing to do.
			for range 3 {
				time.Sleep(300 * time.Millisecond)
				p.poll()
			}
			for _, r := range lab.Requests(testlab.Changes) {
				if r.Service == "sonarr" {
					t.Errorf("deleted from the disk with free space: %s %s", r.Method, r.URI)
				}
			}
			groups, err = reg.DiskGroup.List()
			if err != nil {
				t.Fatal(err)
			}
			for _, g := range groups {
				// The target is 750 GB. The largest movie is 80 GB, so freeing twice
				// the needed 150 GB would end up below this range.
				if left := g.UsedBytes / testlab.GB; g.DiskNumber == 1 && (left > 750 || left <= 670) {
					t.Errorf("disk 1 has %d GB left in use, want just under 750", left)
				}
			}
		})
	}
}

// An app that reports no disk size can still be on a disk of its own. Once the user
// says so, only the full disk of the other app is cleaned up.
func TestLab_ChosenDiskOfUnknownSizeIsSpared(t *testing.T) {
	for _, scenario := range []string{"unknown-disk-size", "unlisted-disk"} {
		t.Run(scenario, func(t *testing.T) {
			p, reg, lab := setupLab(t, scenario, db.ModeAuto)
			group := onlyDiskGroup(t, p, reg)
			users, err := reg.DiskGroup.ListDiskUsers(group.ID)
			if err != nil || len(users) != 2 {
				t.Fatalf("users = %+v (error %v), want Radarr and Sonarr", users, err)
			}
			disks := make(map[uint]int)
			for _, u := range users {
				disks[u.IntegrationID] = map[string]int{"radarr": 1, "sonarr": 2}[u.Name]
			}
			if err := reg.DiskGroup.ChooseDisks(group.ID, disks); err != nil {
				t.Fatal(err)
			}
			// Choosing disks sets both to dry-run.
			if err := reg.DB.Model(&db.DiskGroup{}).Where("1 = 1").Update("mode", db.ModeAuto).Error; err != nil {
				t.Fatal(err)
			}

			for range 2 {
				p.poll()
				waitForEmptyQueue(t, reg)
			}
			changes := lab.Requests(testlab.Changes)
			if len(changes) == 0 {
				t.Error("nothing was deleted from the full disk")
			}
			for _, r := range changes {
				if r.Service != "radarr" {
					t.Errorf("deleted from %s, which is on the other disk: %s %s", r.Service, r.Method, r.URI)
				}
			}
			groups, err := reg.DiskGroup.List()
			if err != nil {
				t.Fatal(err)
			}
			for _, g := range groups {
				if g.AwaitingDiskChoice {
					t.Errorf("the user is asked again for %s", g.DiskID())
				}
			}
		})
	}
}

// A new app on a path with several disks could be on any of them.
func TestLab_AppWithoutADiskIsLeftAlone(t *testing.T) {
	p, reg, lab := setupLab(t, "three-apps", db.ModeAuto)
	chooseDisks(t, reg, "/media", map[string]int{"radarr": 1, "sonarr": 2})

	p.poll()
	time.Sleep(300 * time.Millisecond)

	changed := map[string]int{}
	for _, r := range lab.Requests(testlab.Changes) {
		changed[r.Service]++
	}
	if changed["radarr"] == 0 || len(changed) != 1 {
		t.Errorf("deletions by app = %v, want only radarr", changed)
	}
	groups, err := reg.DiskGroup.List()
	if err != nil || len(groups) == 0 {
		t.Fatalf("disk groups = %+v, %v", groups, err)
	}
	users, err := reg.DiskGroup.ListDiskUsers(groups[0].ID)
	if err != nil || !slices.ContainsFunc(users, func(u services.DiskUser) bool { return u.Name == "radarr-4k" && u.DiskNumber == 0 }) {
		t.Errorf("users = %+v (error %v), want radarr-4k without a disk", users, err)
	}
}

func TestLab_UnreadableDiskChoicesStopTheRun(t *testing.T) {
	p, reg, lab := setupLab(t, "shared-disk", db.ModeAuto)
	events := reg.Bus.Subscribe()
	defer reg.Bus.Unsubscribe(events)
	dbtest.Fail(t, reg.DB, dbtest.Read, "disk_choices", 0)

	p.poll()
	time.Sleep(200 * time.Millisecond)

	if changes := lab.Requests(testlab.Changes); len(changes) != 0 {
		t.Errorf("deleted without knowing the disks: %+v", changes)
	}
	for {
		select {
		case e := <-events:
			if e.EventType() == "engine_error" {
				return
			}
		default:
			t.Fatal("the failure was not reported")
		}
	}
}

// The numbers can no longer be compared once an app is offline, but that does not
// answer whether the apps share the disk.
func TestLab_PauseOutlastsAnOfflineApp(t *testing.T) {
	p, reg, lab := setupLab(t, "different-disks", db.ModeAuto)
	p.poll()
	if err := reg.DB.Model(&db.IntegrationConfig{}).Where("name = ?", "sonarr").Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	if group := onlyDiskGroup(t, p, reg); !group.AwaitingDiskChoice {
		t.Error("the pause ended without an answer")
	}
	time.Sleep(200 * time.Millisecond)
	if changes := lab.Requests(testlab.Changes); len(changes) != 0 {
		t.Errorf("deleted during the pause: %+v", changes)
	}
}

// Radarr reports /data/media and Sonarr only /data. While Radarr is offline, Sonarr's
// shows must stay in the group at /data/media, or they would get a new one in the
// default mode. Two runs, because the first one updates the links of the group.
func TestLab_NestedPathOutlastsAnOfflineApp(t *testing.T) {
	disable := func(t *testing.T, reg *services.Registry) {
		t.Helper()
		if err := reg.DB.Model(&db.IntegrationConfig{}).Where("name = ?", "radarr").Update("enabled", false).Error; err != nil {
			t.Fatal(err)
		}
	}
	t.Run("paused", func(t *testing.T) {
		p, reg, _ := setupLab(t, "nested-paths", db.ModeAuto)
		onlyDiskGroup(t, p, reg)
		disable(t, reg)
		for range 2 {
			if g := onlyDiskGroup(t, p, reg); g.MountPath != "/data/media" || g.StaleSince != nil || !g.AwaitingDiskChoice {
				t.Errorf("group = %+v, want the paused one at /data/media", g)
			}
		}
	})
	t.Run("disk chosen", func(t *testing.T) {
		p, reg, _ := setupLab(t, "nested-paths", db.ModeDryRun)
		chooseDisks(t, reg, "/data/media", map[string]int{"radarr": 1, "sonarr": 2})
		p.poll()
		disable(t, reg)
		for range 2 {
			p.poll()
			groups, err := reg.DiskGroup.List()
			if err != nil || len(groups) != 2 || groups[1].DiskNumber != 2 || groups[1].StaleSince != nil {
				t.Errorf("groups = %+v (error %v), want disk 2 at /data/media to stay in use", groups, err)
			}
		}
	})
}

// The user may confirm that apps with different numbers share a disk, as with ZFS.
func TestLab_ConfirmedAppsAreNotPaused(t *testing.T) {
	p, reg, lab := setupLab(t, "different-disks", db.ModeAuto)
	chooseDisks(t, reg, "/media", map[string]int{"radarr": 1, "sonarr": 1})
	if group := onlyDiskGroup(t, p, reg); group.AwaitingDiskChoice {
		t.Error("paused although the user confirmed the disk")
	}
	waitForChanges(t, lab)
}

// Jobs that the engine queued before the pause must not run anymore. What the user
// deletes must still be deleted.
func TestLab_PauseStopsQueuedEngineJobsOnly(t *testing.T) {
	p, reg, lab := setupLab(t, "shared-disk", db.ModeAuto)
	reg.Deletion.SetTestPace(rate.NewLimiter(rate.Inf, 1), 500*time.Millisecond)
	group := onlyDiskGroup(t, p, reg)
	if reg.Deletion.QueueLen() == 0 {
		t.Fatal("the engine queued nothing, so this test proves nothing")
	}
	if err := reg.DB.Model(&group).Update("awaiting_disk_choice", true).Error; err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for reg.Deletion.QueueLen() > 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if changes := lab.Requests(testlab.Changes); len(changes) != 0 {
		t.Fatalf("the engine deleted during the pause: %+v", changes)
	}

	configs, err := reg.Integration.List()
	if err != nil {
		t.Fatal(err)
	}
	radarr := configs[slices.IndexFunc(configs, func(c db.IntegrationConfig) bool { return c.Name == "radarr" })]
	result, err := reg.Deletion.QueueManual([]approval.ManualDeleteRequest{{
		MediaName: "Serenity Rising", MediaType: "movie", IntegrationID: radarr.ID, ExternalID: "4",
	}}, reg.Approval)
	if err != nil || result.Queued != 1 {
		t.Fatalf("QueueManual = %+v, %v", result, err)
	}
	if changes := waitForChanges(t, lab); changes[0].Body != `{"movieFileIds":[4]}` || len(changes) > 2 {
		t.Errorf("changes = %+v, want only the movie that the user chose", changes)
	}
}

// waitForChanges returns the changes once there are any.
func waitForChanges(t *testing.T, lab *testlab.Lab) []testlab.Request {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if changes := lab.Requests(testlab.Changes); len(changes) != 0 {
			return changes
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("nothing was deleted")
	return nil
}

// From the pause to the user's answer to cleanup, without touching the database.
func TestLab_AnswerEndsThePause(t *testing.T) {
	p, reg, lab := setupLab(t, "three-apps", db.ModeAuto)
	group := onlyDiskGroup(t, p, reg)
	users, err := reg.DiskGroup.ListDiskUsers(group.ID)
	if err != nil || len(users) != 3 {
		t.Fatalf("users = %+v (error %v), want 3", users, err)
	}
	disks := map[uint]int{}
	for _, u := range users {
		disks[u.IntegrationID] = 1
		if u.Type == "sonarr" {
			disks[u.IntegrationID] = 2
		}
	}
	if err := reg.DiskGroup.ChooseDisks(group.ID, disks); err != nil {
		t.Fatal(err)
	}

	// Both disks start in dry-run.
	p.poll()
	time.Sleep(200 * time.Millisecond)
	if changes := lab.Requests(testlab.Changes); len(changes) != 0 {
		t.Fatalf("deleted before the user turned cleanup on again: %+v", changes)
	}
	groups, err := reg.DiskGroup.List()
	if err != nil || len(groups) != 2 {
		t.Fatalf("disk groups = %+v (error %v), want 2", groups, err)
	}
	for _, g := range groups {
		if want := map[int]int64{1: 900, 2: 200}[g.DiskNumber]; g.UsedBytes/testlab.GB != want {
			t.Errorf("disk %d uses %d GB, want %d", g.DiskNumber, g.UsedBytes/testlab.GB, want)
		}
		if _, err := reg.DiskGroup.UpdateThresholds(g.ID, g.ThresholdPct, g.TargetPct, nil, db.ModeAuto, nil); err != nil {
			t.Fatal(err)
		}
	}

	p.poll()
	waitForChanges(t, lab)
	time.Sleep(200 * time.Millisecond)
	for _, r := range lab.Requests(testlab.Changes) {
		if r.Service == "sonarr" {
			t.Errorf("deleted from the disk with free space: %s %s", r.Method, r.URI)
		}
	}
}
