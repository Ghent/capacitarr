package poller

import (
	"testing"
	"time"

	"golang.org/x/time/rate"

	"capacitarr/internal/db"
	"capacitarr/internal/services"
	"capacitarr/internal/services/approval"
	"capacitarr/internal/testlab"
)

// stuckLab starts a run whose first deletion never ends until release is called, and
// waits until Capacitarr gives up on it.
func stuckLab(t *testing.T, mode string) (p *Poller, reg *services.Registry, lab *testlab.Lab, release func()) {
	t.Helper()
	p, reg, lab = setupLab(t, "shared-disk", mode)
	reg.Deletion.SetTestDeleteWait(10*time.Millisecond, 200*time.Millisecond)
	block := make(chan struct{})
	open := false
	release = func() {
		if !open {
			open = true
			close(block)
		}
	}
	t.Cleanup(release) // The lab cannot stop while a request waits
	lab.BeforeDelete(func(string) error { <-block; return nil })
	if mode == db.ModeSunset {
		setUpSunset(t, p, reg)
	}
	p.poll()
	deadline := time.Now().Add(10 * time.Second)
	for len(theGroup(t, reg).StuckDeletions) == 0 || reg.Engine.IsRunning() {
		if time.Now().After(deadline) {
			t.Fatal("the disk was not paused, or the run did not end")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return p, reg, lab, release
}

func theGroup(t *testing.T, reg *services.Registry) db.DiskGroup {
	t.Helper()
	groups, err := reg.DiskGroup.List()
	if err != nil || len(groups) != 1 {
		t.Fatalf("disk groups = %+v (error %v), want 1", groups, err)
	}
	return groups[0]
}

// actions counts the audit log entries of each action.
func actions(t *testing.T, reg *services.Registry) map[string]int {
	t.Helper()
	entries, err := reg.AuditLog.ListRecent(100)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, e := range entries {
		counts[e.Action]++
	}
	return counts
}

func TestLab_StuckDeletionPausesTheDisk(t *testing.T) {
	for _, mode := range []string{db.ModeAuto, db.ModeSunset} {
		t.Run(mode, func(t *testing.T) {
			p, reg, lab, release := stuckLab(t, mode)
			if n := len(lab.Requests(testlab.Changes)); n > 1 {
				t.Errorf("sent %d deletions, want the rest of the queue to be dropped", n)
			}
			p.poll()
			time.Sleep(100 * time.Millisecond)
			if reg.Engine.IsRunning() || len(theGroup(t, reg).StuckDeletions) != 1 {
				t.Error("the disk did not stay paused")
			}
			if a := actions(t, reg); a[db.ActionDeleted] != 0 || a[db.ActionPendingDelete] != 1 {
				t.Errorf("audit log = %v, want one pending deletion", a)
			}

			// The app finishes after all.
			release()
			deadline := time.Now().Add(5 * time.Second)
			for usedOnLab(t, reg) == 900*testlab.GB && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			p.poll()
			if len(theGroup(t, reg).StuckDeletions) != 0 {
				t.Error("the disk is still paused although the files are gone")
			}
			settle(t, reg)
			wantTargetReachedOnce(t, reg)
			if a := actions(t, reg); a[db.ActionPendingDelete] != a[db.ActionDeleted] {
				t.Errorf("audit log = %v, want a result for every deletion", a)
			}
		})
	}
}

func TestLab_UserResumesAStuckDisk(t *testing.T) {
	_, reg, _, _ := stuckLab(t, db.ModeAuto)
	group := theGroup(t, reg)
	started := reg.Bus.Subscribe()
	defer reg.Bus.Unsubscribe(started)
	if err := reg.DiskGroup.ResumeCleanup(group.ID); err != nil {
		t.Fatal(err)
	}
	if theGroup(t, reg).Paused() {
		t.Error("the disk is still paused")
	}
	if a := actions(t, reg); a[db.ActionPendingDelete] != 1 || a[db.ActionDeleted] != 0 || a[db.ActionFailed] != 0 {
		t.Errorf("audit log = %v, want one deletion without a result", a)
	}
	for timeout := time.After(100 * time.Millisecond); ; {
		select {
		case e := <-started:
			if e.EventType() == "manual_run_triggered" {
				t.Error("resuming started a run")
			}
			continue
		case <-timeout:
		}
		break
	}
}

// Only the engine is paused.
func TestLab_UserCanDeleteOnAStuckDisk(t *testing.T) {
	_, reg, lab, release := stuckLab(t, db.ModeAuto)
	stuck := theGroup(t, reg).StuckDeletions[0]
	release()
	settle(t, reg)
	movie := "4"
	if stuck.ExternalID == movie {
		movie = "1"
	}
	before := len(lab.Requests(testlab.Changes))
	result, err := reg.Deletion.QueueManual([]approval.ManualDeleteRequest{{
		MediaName: "Serenity", MediaType: "movie", IntegrationID: integrationNamed(t, reg, "radarr").ID, ExternalID: movie,
	}}, reg.Approval)
	if err != nil || result.Queued != 1 {
		t.Fatalf("QueueManual = %+v, %v", result, err)
	}
	settle(t, reg)
	if len(lab.Requests(testlab.Changes)) == before {
		t.Error("the user's deletion was not sent")
	}
}

// After a restart nothing is resumed. Capacitarr decides again from current data.
func TestLab_RestartDuringADeletion(t *testing.T) {
	_, reg, lab := setupLab(t, "shared-disk", db.ModeAuto)
	block, deleting := make(chan struct{}), make(chan struct{}, 10)
	t.Cleanup(func() { close(block) })
	lab.BeforeDelete(func(string) error { deleting <- struct{}{}; <-block; return nil })
	stopped := services.NewDeletionService(reg.Bus, reg.AuditLog)
	stopped.SetTestPace(rate.NewLimiter(rate.Inf, 1), 0)
	stopped.SetDependencies(services.DeletionDeps{
		Protection: services.NewProtectionChecker(reg.Rules, reg.Preview, reg.Integration),
		Settings:   reg.Settings, Engine: reg.Engine, Metrics: reg.Metrics, Approval: reg.Approval, Snoozer: reg.Approval,
		DiskGroups: reg.DiskGroup, Clients: services.NewClientResolver(reg.Integration), SunsetCleaner: noHolds{},
	})
	stopped.Start()
	if _, err := stopped.QueueManual([]approval.ManualDeleteRequest{{
		MediaName: "Serenity Rising", MediaType: "movie", IntegrationID: integrationNamed(t, reg, "radarr").ID, ExternalID: "4",
	}}, reg.Approval); err != nil {
		t.Fatal(err)
	}
	if err := reg.DB.Model(&db.PreferenceSet{}).Where("id = 1").Update("default_disk_group_mode", db.ModeAuto).Error; err != nil {
		t.Fatal(err)
	}
	select {
	case <-deleting:
	case <-time.After(5 * time.Second):
		t.Fatal("no deletion started")
	}
	start := time.Now()
	stopped.Stop()
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("stopping took %s, want it not to wait for the app", took)
	}
	if a := actions(t, reg); a[db.ActionPendingDelete] != 1 || len(a) != 1 {
		t.Errorf("audit log = %v, want one deletion without a result", a)
	}
}

type noHolds struct{}

func (noHolds) RemoveCompleted(uint) error   { return nil }
func (noHolds) UnclaimExpired(uint) error    { return nil }
func (noHolds) CancelHolds([]uint) error     { return nil }
func (noHolds) IsClaimed(uint) (bool, error) { return true, nil }

// What the user deletes also holds back the next run.
func TestLab_UserDeletionHoldsBackRuns(t *testing.T) {
	p, reg, _ := setupLab(t, "shared-disk", db.ModeDryRun)
	group := onlyDiskGroup(t, p, reg)
	settle(t, reg)
	if err := reg.DB.Model(&group).Update("mode", db.ModeAuto).Error; err != nil {
		t.Fatal(err)
	}
	reg.Deletion.SetTestPace(rate.NewLimiter(rate.Inf, 1), 300*time.Millisecond)
	if _, err := reg.Deletion.QueueManual([]approval.ManualDeleteRequest{{
		MediaName: "Serenity Rising", MediaType: "movie", IntegrationID: integrationNamed(t, reg, "radarr").ID, ExternalID: "4",
	}}, reg.Approval); err != nil {
		t.Fatal(err)
	}
	if got := reg.Engine.TriggerRun(); got != services.EngineStatusAlreadyRunning {
		t.Errorf("TriggerRun = %q", got)
	}
	p.poll()
	if n := reg.Deletion.QueueLen(); n != 1 {
		t.Errorf("%d items queued, want only the user's", n)
	}
	settle(t, reg)
	if got := reg.Engine.TriggerRun(); got != services.EngineStatusStarted {
		t.Errorf("TriggerRun after the deletion = %q", got)
	}
}
