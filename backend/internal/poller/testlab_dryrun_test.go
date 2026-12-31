package poller

import (
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/services"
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
