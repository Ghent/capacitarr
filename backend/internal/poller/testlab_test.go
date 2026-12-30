package poller

import (
	"strings"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"capacitarr/internal/db"
	"capacitarr/internal/engine"
	"capacitarr/internal/services"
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
	return New(reg), reg, lab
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
	p, reg, lab := setupLab(t, "shared-disk", db.ModeAuto)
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
// (#147). Deleting from the wrong one frees nothing on the full one, so nothing may
// be deleted until the user says which apps share a disk.
func TestLab_DisagreeingAppsAreNotCleanedUp(t *testing.T) {
	for _, scenario := range []string{"different-disks", "equal-size-disks", "three-apps"} {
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
			time.Sleep(200 * time.Millisecond) // Time for the deletion worker to act
			for _, r := range lab.Requests(testlab.Changes) {
				t.Errorf("deleted from %s: %s %s %s", r.Service, r.Method, r.URI, r.Body)
			}
		})
	}
}
