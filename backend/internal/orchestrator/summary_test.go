package orchestrator

import (
	"errors"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/engine"
	"capacitarr/internal/integrations"
	"capacitarr/internal/services"
)

// These tests cover what a run records for its summary if it did nothing on a full disk
// (#220).

type failingApproval struct {
	stubApproval
	snoozeErr, saveErr error
}

func (s *failingApproval) ListSnoozedKeys(uint) (map[string]bool, error) { return nil, s.snoozeErr }
func (s *failingApproval) BulkUpsertPending([]db.ApprovalQueueItem) (int, int, error) {
	return 0, 0, s.saveErr
}

type failingSunset struct {
	*capturingSunset
	reviewErr, saveErr error
}

func (s failingSunset) Review(uint, services.SunsetCheck, services.SunsetDeps) (services.SunsetReview, error) {
	return services.SunsetReview{}, s.reviewErr
}
func (s failingSunset) BulkQueueSunset([]db.SunsetQueueItem, services.SunsetDeps) (int, error) {
	return 0, s.saveErr
}

// evaluateFullDisk evaluates a disk that is 90% full.
func evaluateFullDisk(mode string, approval Approval, sunset Sunset, change func(*db.DiskGroup)) *GroupAccumulator {
	o := New(Deps{
		Approval: approval, Sunset: sunset, Deletion: &stubDeletion{},
		Integrations: &stubIntegrations{}, Bus: &stubPublisher{},
	})
	group := sunsetEscalateGroup()
	group.Mode = mode
	if change != nil {
		change(&group)
	}
	acc := NewRunAccumulator()
	o.EvaluateDiskGroup(acc, group, onlyDisk(group),
		[]integrations.MediaItem{sizedMovie("Serenity", "m-1", 12), sizedMovie("Serenity 2", "m-2", 12)}, registryWithDeleter(), 1,
		db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc}, map[string]int{"file_size": 10}, nil,
		&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
	)
	return acc.Groups[group.ID]
}

func TestEvaluateDiskGroup_RecordsWhyItFailed(t *testing.T) {
	broken := errors.New("disk I/O error")
	notCritical := func(g *db.DiskGroup) { g.ThresholdPct = 95 }
	for name, tt := range map[string]struct {
		mode     string
		approval failingApproval
		sunset   failingSunset
		change   func(*db.DiskGroup)
		want     string
	}{
		"nothing fails":                    {mode: db.ModeAuto},
		"nothing fails in sunset mode":     {mode: db.ModeSunset},
		"snoozed items, auto":              {mode: db.ModeAuto, approval: failingApproval{snoozeErr: broken}, want: failedOnError},
		"snoozed items, sunset":            {mode: db.ModeSunset, approval: failingApproval{snoozeErr: broken}, want: failedOnError},
		"saving the approval items":        {mode: db.ModeApproval, approval: failingApproval{saveErr: broken}, want: failedOnError},
		"checking the countdown":           {mode: db.ModeSunset, sunset: failingSunset{reviewErr: broken}, want: failedOnError},
		"loading the countdown":            {mode: db.ModeSunset, sunset: failingSunset{capturingSunset: &capturingSunset{heldErr: broken}}, change: notCritical, want: failedOnError},
		"saving the countdown":             {mode: db.ModeSunset, sunset: failingSunset{saveErr: broken}, change: notCritical, want: failedOnError},
		"deleting items of the countdown":  {mode: db.ModeSunset, sunset: failingSunset{capturingSunset: &capturingSunset{escalateErr: broken}}, want: failedOnError},
		"no sunset threshold":              {mode: db.ModeSunset, change: func(g *db.DiskGroup) { g.SunsetPct = nil }, want: failedWithoutThreshold},
		"below the level, nothing to load": {mode: db.ModeAuto, approval: failingApproval{snoozeErr: broken}, change: notCritical},
	} {
		t.Run(name, func(t *testing.T) {
			if tt.sunset.capturingSunset == nil {
				tt.sunset.capturingSunset = &capturingSunset{}
			}
			got := evaluateFullDisk(tt.mode, &tt.approval, tt.sunset, tt.change)
			if got.FailReason != tt.want || got.PauseReason != "" {
				t.Errorf("fail reason %q, pause reason %q, want %q and none", got.FailReason, got.PauseReason, tt.want)
			}
		})
	}
}

func TestEvaluateDiskGroup_RecordsWhetherACleanupWasNeeded(t *testing.T) {
	for name, tt := range map[string]struct {
		mode       string
		change     func(*db.DiskGroup)
		want       bool
		wantPaused bool
	}{
		"above the threshold": {mode: db.ModeAuto, want: true},
		"below the threshold": {mode: db.ModeAuto, change: func(g *db.DiskGroup) { g.ThresholdPct = 95 }},
		"sunset goes by its own threshold": {mode: db.ModeSunset, want: true,
			change: func(g *db.DiskGroup) { g.ThresholdPct = 95 }},
		"paused":              {mode: db.ModeAuto, change: func(g *db.DiskGroup) { g.AwaitingDiskChoice = true }, wantPaused: true},
		"never for a dry run": {mode: db.ModeDryRun, change: func(g *db.DiskGroup) { g.AwaitingDiskChoice = true }, want: true},
	} {
		t.Run(name, func(t *testing.T) {
			got := evaluateFullDisk(tt.mode, &stubApproval{}, &capturingSunset{}, tt.change)
			if got.CleanupNeeded != tt.want || (got.PauseReason != "") != tt.wantPaused {
				t.Errorf("cleanup needed %v, pause reason %q, want %v and paused %v", got.CleanupNeeded, got.PauseReason, tt.want, tt.wantPaused)
			}
		})
	}
}
