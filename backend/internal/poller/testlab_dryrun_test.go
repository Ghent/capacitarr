package poller

import (
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/services"
	"capacitarr/internal/services/approval"
	"capacitarr/internal/testlab"
)

func setMode(t *testing.T, reg *services.Registry, mode string) {
	t.Helper()
	group := theGroup(t, reg)
	if _, err := reg.DiskGroup.UpdateThresholds(group.ID, group.ThresholdPct, group.TargetPct, nil, mode, nil); err != nil {
		t.Fatal(err)
	}
}

// A dry run deletes nothing, so there is no reason to hold it back.
func TestLab_DryRunWorksWhileTheDisksAreUnknown(t *testing.T) {
	p, reg, lab := setupLab(t, "different-disks", db.ModeDryRun)
	if !onlyDiskGroup(t, p, reg).AwaitingDiskChoice {
		t.Fatal("the user is not asked for the disks, so this test proves nothing")
	}
	waitForEmptyQueue(t, reg)
	simulated := actions(t, reg)[db.ActionDryDelete]
	if simulated == 0 {
		t.Error("the dry run did nothing")
	}

	// The disks are still unknown, so a real mode must not delete anything.
	setMode(t, reg, db.ModeAuto)
	p.poll()
	waitForEmptyQueue(t, reg)
	if changes := lab.Requests(testlab.Changes); len(changes) != 0 {
		t.Errorf("deleted during the pause: %+v", changes)
	}
	if got := actions(t, reg)[db.ActionDryDelete]; got != simulated {
		t.Errorf("%d simulated deletions, want still %d", got, simulated)
	}
}

// If a run cannot update which apps use a disk, a manual delete must still follow the
// mode of that disk, and not the default for new ones (#205).
func TestLab_ManualDeleteIsSimulatedAfterAFailedLinkUpdate(t *testing.T) {
	p, reg, lab := setupLab(t, "shared-disk", db.ModeDryRun)
	group := onlyDiskGroup(t, p, reg)
	waitForEmptyQueue(t, reg)
	simulated := actions(t, reg)[db.ActionDryDelete]
	if err := reg.DB.Model(&db.PreferenceSet{}).Where("id = 1").Update("default_disk_group_mode", db.ModeAuto).Error; err != nil {
		t.Fatal(err)
	}

	const deleted = 99 // An integration that was deleted during the run
	radarr := integrationNamed(t, reg, "radarr").ID
	if err := reg.DiskGroup.SyncIntegrationLinks(group.ID, []uint{deleted, radarr}); err == nil {
		t.Fatal("the update did not fail, so this test proves nothing")
	}
	result, err := reg.Deletion.QueueManual([]approval.ManualDeleteRequest{{
		MediaName: "Serenity", MediaType: "movie", IntegrationID: radarr, ExternalID: "1",
	}}, reg.Approval)
	if err != nil || result.Queued != 1 {
		t.Fatalf("QueueManual = %+v, %v", result, err)
	}
	waitForEmptyQueue(t, reg)
	if changes := lab.Requests(testlab.Changes); len(changes) != 0 {
		t.Errorf("deleted from a disk in dry-run mode: %+v", changes)
	}
	if got := actions(t, reg)[db.ActionDryDelete]; got != simulated+1 {
		t.Errorf("%d simulated deletions, want %d", got, simulated+1)
	}
}

func TestLab_DryRunWorksOnAStuckDisk(t *testing.T) {
	p, reg, lab, _ := stuckLab(t, db.ModeAuto)
	sent := len(lab.Requests(testlab.Changes))
	setMode(t, reg, db.ModeDryRun)
	p.poll()
	settle(t, reg)
	if actions(t, reg)[db.ActionDryDelete] == 0 {
		t.Error("the dry run did nothing")
	}
	if len(theGroup(t, reg).StuckDeletions) != 1 {
		t.Error("the dry run ended the pause")
	}

	setMode(t, reg, db.ModeAuto)
	p.poll()
	settle(t, reg)
	if got := len(lab.Requests(testlab.Changes)); got != sent {
		t.Errorf("sent %d deletions during the pause", got-sent)
	}
}
