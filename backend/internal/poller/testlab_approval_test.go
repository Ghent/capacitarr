package poller

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"capacitarr/internal/db"
	"capacitarr/internal/services"
	"capacitarr/internal/testlab"
)

// approveFirst approves the first item that waits for the user.
func approveFirst(t *testing.T, reg *services.Registry) db.ApprovalQueueItem {
	t.Helper()
	items, err := reg.Approval.ListQueue(db.StatusPending, 100, nil)
	if err != nil || len(items) == 0 {
		t.Fatalf("approval queue = %+v (error %v), want items", items, err)
	}
	if _, err := reg.Approval.ExecuteApproval(items[0].ID, services.ExecuteApprovalDeps{Deletion: reg.Deletion}); err != nil {
		t.Fatal(err)
	}
	return items[0]
}

// approvalStatuses returns the status of every approval queue row of an item.
func approvalStatuses(t *testing.T, reg *services.Registry, item db.ApprovalQueueItem) []string {
	t.Helper()
	statuses := []string{}
	if err := reg.DB.Model(&db.ApprovalQueueItem{}).
		Where("integration_id = ? AND external_id = ?", item.IntegrationID, item.ExternalID).
		Pluck("status", &statuses).Error; err != nil {
		t.Fatal(err)
	}
	return statuses
}

func wantPendingOnce(t *testing.T, reg *services.Registry, item db.ApprovalQueueItem, when string) {
	t.Helper()
	if got := approvalStatuses(t, reg, item); len(got) != 1 || got[0] != db.StatusPending {
		t.Errorf("%s, %q has the approval statuses %v, want it to be pending once", when, item.MediaName, got)
	}
}

func TestLab_ApprovalComesBackIfNothingWasDeleted(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*services.Registry, *testlab.Lab)
		after func(*testing.T, *services.Registry, db.ApprovalQueueItem)
	}{
		{
			name: "the app reports an error",
			setup: func(_ *services.Registry, lab *testlab.Lab) {
				lab.BeforeDelete(func(string) error { return errors.New("permission denied") })
			},
		},
		{
			name: "the user cancels it",
			setup: func(reg *services.Registry, _ *testlab.Lab) {
				reg.Deletion.SetTestPace(rate.NewLimiter(rate.Inf, 1), time.Second)
			},
			after: func(t *testing.T, reg *services.Registry, item db.ApprovalQueueItem) {
				if !reg.Deletion.CancelDeletion(item.DiskGroupID, item.IntegrationID, item.ExternalID) {
					t.Fatal("the deletion was not queued")
				}
			},
		},
		{
			name: "deletions are turned off",
			setup: func(reg *services.Registry, _ *testlab.Lab) {
				reg.Deletion.SetTestPace(rate.NewLimiter(rate.Inf, 1), time.Second)
			},
			after: func(_ *testing.T, reg *services.Registry, _ db.ApprovalQueueItem) { reg.Deletion.ReleaseQueue() },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, reg, lab := setupLab(t, "shared-disk", db.ModeApproval)
			tt.setup(reg, lab)
			p.poll()
			item := approveFirst(t, reg)
			if tt.after != nil {
				tt.after(t, reg, item)
			}
			settle(t, reg)
			wantPendingOnce(t, reg, item, "after the deletion ended")
			p.poll()
			wantPendingOnce(t, reg, item, "after the next run")
		})
	}
}

// However many items a run selects, all of them must be offered (#203).
func TestLab_ApprovalOffersEveryItemOfALargeRun(t *testing.T) {
	const needed = 1500 // Of 3,000 movies with 0.1 GB each
	movies := make([]testlab.Movie, 2*needed)
	for i := range movies {
		movies[i] = testlab.Movie{Title: fmt.Sprintf("Serenity %d", i+1), Year: 2005, Size: testlab.GB / 10}
	}
	lab := testlab.New(testlab.Entry{Name: "radarr", Service: testlab.NewRadarr(
		testlab.Storage{
			Mounts:      []testlab.Mount{{Path: "/movies", Disk: testlab.NewDisk(1000*testlab.GB, 600*testlab.GB)}},
			RootFolders: []string{"/movies"},
		}, movies...,
	)})
	p, reg := connectLab(t, lab, db.ModeApproval) // 90% full, and 150 GB must go
	for run := range 2 {
		p.poll()
		pending, err := reg.Approval.ListQueue(db.StatusPending, 2*needed, nil)
		if err != nil {
			t.Fatal(err)
		}
		if missing := needed - len(pending); missing < -1 || missing > 1 { // Sizes are rounded
			t.Errorf("run %d offers %d movies, want %d", run+1, len(pending), needed)
		}
	}
}

// Nobody knows yet whether the item will be deleted, so the user is not asked again
// until the app has finished or the user resumed the disk.
func TestLab_ApprovalOfAStuckDeletion(t *testing.T) {
	for _, resumed := range []bool{true, false} {
		name := "the app finishes"
		if resumed {
			name = "the user resumes the disk"
		}
		t.Run(name, func(t *testing.T) {
			p, reg, lab := setupLab(t, "shared-disk", db.ModeApproval)
			reg.Deletion.SetTestDeleteWait(10*time.Millisecond, 200*time.Millisecond)
			p.poll()
			block := make(chan struct{})
			lab.BeforeDelete(func(string) error { <-block; return nil })
			item := approveFirst(t, reg)
			settle(t, reg)
			if got := approvalStatuses(t, reg, item); len(got) != 1 || got[0] != db.StatusApproved {
				t.Errorf("while the deletion is stuck, the approval statuses are %v, want approved", got)
			}

			if resumed {
				if err := reg.DiskGroup.ResumeCleanup(theGroup(t, reg).ID); err != nil {
					t.Fatal(err)
				}
				p.poll()
				wantPendingOnce(t, reg, item, "after the user resumed the disk")
				close(block) // The lab cannot stop while a request waits
				return
			}
			close(block)
			deadline := time.Now().Add(5 * time.Second)
			for usedOnLab(t, reg) == 900*testlab.GB && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			p.poll()
			if got := approvalStatuses(t, reg, item); len(got) != 0 {
				t.Errorf("after the app deleted it, the approval statuses are %v, want none", got)
			}
		})
	}
}
