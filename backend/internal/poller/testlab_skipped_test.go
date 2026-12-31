package poller

import (
	"slices"
	"testing"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/events"
	"capacitarr/internal/services"
	"capacitarr/internal/testlab"
)

var allModes = []string{db.ModeDryRun, db.ModeApproval, db.ModeAuto, db.ModeSunset}

// skipLab is a lab with one disk that is 90% full, of which 15 GB must be freed. The
// largest movies are selected first. The first and the last one are in a collection.
type skipLab struct {
	p      *Poller
	reg    *services.Registry
	lab    *testlab.Lab
	group  db.DiskGroup
	events chan events.Event
	since  uint // The last audit log entry before the test
}

func setUpSkipLab(t *testing.T, mode string, collectionDeletion bool) skipLab {
	t.Helper()
	const collection = "Serenity Collection"
	lab := testlab.New(testlab.Entry{Name: "radarr", Service: testlab.NewRadarr(
		testlab.Storage{
			Mounts:      []testlab.Mount{{Path: "/movies", Disk: testlab.NewDisk(100*testlab.GB, 49*testlab.GB)}},
			RootFolders: []string{"/movies"},
		},
		testlab.Movie{Title: "Serenity", Year: 2005, Size: 16 * testlab.GB, Collection: collection},
		testlab.Movie{Title: "Serenity 2", Year: 2006, Size: 10 * testlab.GB},
		testlab.Movie{Title: "Serenity 3", Year: 2007, Size: 8 * testlab.GB},
		testlab.Movie{Title: "Serenity 4", Year: 2008, Size: 7 * testlab.GB, Collection: collection},
	)})
	p, reg := connectLab(t, lab, db.ModeDryRun)
	for _, err := range []error{
		reg.DB.Model(&db.ScoringFactorWeight{}).Where("factor_key <> ?", "file_size").Update("weight", 0).Error,
		reg.DB.Model(&db.IntegrationConfig{}).Where("name = ?", "radarr").Update("collection_deletion", collectionDeletion).Error,
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	s := skipLab{p: p, reg: reg, lab: lab, group: onlyDiskGroup(t, p, reg)}
	waitForEmptyQueue(t, reg)

	// In sunset mode, the disk is not critically full.
	updates := map[string]any{"mode": mode, "threshold_pct": 85, "target_pct": 75}
	if mode == db.ModeSunset {
		updates["threshold_pct"], updates["sunset_pct"] = 95, 75
	}
	if err := reg.DB.Model(&s.group).Updates(updates).Error; err != nil {
		t.Fatal(err)
	}
	if err := reg.DB.Model(&db.AuditLogEntry{}).Select("COALESCE(MAX(id), 0)").Scan(&s.since).Error; err != nil {
		t.Fatal(err)
	}
	s.events = reg.Bus.Subscribe()
	t.Cleanup(func() { reg.Bus.Unsubscribe(s.events) })
	return s
}

func (s skipLab) snooze(t *testing.T, title, externalID string) {
	t.Helper()
	radarr := integrationNamed(t, s.reg, "radarr").ID
	if _, err := s.reg.Approval.CreateSnoozedEntry(title, "movie", radarr, externalID, &s.group.ID, 24); err != nil {
		t.Fatal(err)
	}
}

func (s skipLab) run(t *testing.T) {
	t.Helper()
	s.p.poll()
	waitForEmptyQueue(t, s.reg)
}

// selected returns the movies that runs selected since the setup, whatever the mode
// does with them.
func (s skipLab) selected(t *testing.T) []string {
	t.Helper()
	names := []string{}
	var err error
	switch s.group.Mode {
	case db.ModeApproval:
		err = s.reg.DB.Model(&db.ApprovalQueueItem{}).Where("status = ?", db.StatusPending).Pluck("media_name", &names).Error
	case db.ModeSunset:
		err = s.reg.DB.Model(&db.SunsetQueueItem{}).Where("status = ?", db.SunsetStatusPending).Pluck("media_name", &names).Error
	default:
		action := db.ActionDeleted
		if s.group.Mode == db.ModeDryRun {
			action = db.ActionDryDelete
		}
		err = s.reg.DB.Model(&db.AuditLogEntry{}).Where("id > ? AND action = ?", s.since, action).
			Distinct().Pluck("media_name", &names).Error
	}
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(names)
	return names
}

func (s skipLab) wantSelected(t *testing.T, want ...string) {
	t.Helper()
	if got := s.selected(t); !slices.Equal(got, want) {
		t.Errorf("selected %q, want %q", got, want)
	}
}

// shortfalls returns the messages about runs that could not free enough.
func (s skipLab) shortfalls() []string {
	messages := []string{}
	for {
		select {
		case event := <-s.events:
			if event.EventType() == "target_not_reached" {
				messages = append(messages, event.EventMessage())
			}
		default:
			return messages
		}
	}
}

// Every mode must select the same movies, and go on when it skips one (#193).
func TestLab_RunGoesOnAfterSkippedItems(t *testing.T) {
	tests := []struct {
		name       string
		collection bool
		skip       func(*testing.T, skipLab)
		want       []string
	}{
		{"nothing is skipped", false, func(*testing.T, skipLab) {}, []string{"Serenity"}},
		{"a snoozed movie", false, func(t *testing.T, s skipLab) { s.snooze(t, "Serenity", "1") }, []string{"Serenity 2", "Serenity 3"}},
		{"a collection with a snoozed movie", true, func(t *testing.T, s skipLab) { s.snooze(t, "Serenity 4", "4") }, []string{"Serenity 2", "Serenity 3"}},
	}
	for _, tt := range tests {
		for _, mode := range allModes {
			t.Run(tt.name+", "+mode, func(t *testing.T) {
				s := setUpSkipLab(t, mode, tt.collection)
				tt.skip(t, s)
				for range 3 { // Later runs must not add more
					s.run(t)
					s.wantSelected(t, tt.want...)
				}
				if got := s.shortfalls(); len(got) != 0 {
					t.Errorf("reported %q, although the run found enough", got)
				}
				if mode != db.ModeAuto {
					if changes := s.lab.Requests(testlab.Changes); len(changes) != 0 {
						t.Errorf("%s mode sent %+v", mode, changes)
					}
				} else if used := usedOnLab(t, s.reg) / testlab.GB; used > 75 {
					t.Errorf("%d GB in use, want at most 75", used)
				}
			})
		}
	}
}

// A saved item is not deleted anymore, so another one has to go instead.
func TestLab_RunGoesOnAfterASavedSunsetItem(t *testing.T) {
	s := setUpSkipLab(t, db.ModeSunset, false)
	now := time.Now().UTC()
	if err := s.reg.DB.Create(&db.SunsetQueueItem{
		MediaName: "Serenity", MediaType: "movie", IntegrationID: integrationNamed(t, s.reg, "radarr").ID, ExternalID: "1",
		SizeBytes: 16 * testlab.GB, DiskGroupID: s.group.ID, Trigger: db.TriggerEngine,
		Status: db.SunsetStatusSaved, SavedAt: &now, DeletionDate: now.AddDate(0, 0, 30),
	}).Error; err != nil {
		t.Fatal(err)
	}
	for range 3 {
		s.run(t)
		s.wantSelected(t, "Serenity 2", "Serenity 3")
	}
}

func TestLab_RunReportsThatItCouldNotFreeEnough(t *testing.T) {
	for _, mode := range allModes {
		t.Run(mode, func(t *testing.T) {
			s := setUpSkipLab(t, mode, false)
			s.snooze(t, "Serenity", "1")
			s.snooze(t, "Serenity 2", "2")
			s.snooze(t, "Serenity 3", "3")
			s.run(t)
			s.wantSelected(t, "Serenity 4")
			got := s.shortfalls()
			if len(got) != 1 || got[0] != "Could not free enough on /movies: 8.0 GB more needed (skipped: 3, failed: 0)" {
				t.Errorf("reported %q, want 8 GB missing", got)
			}
		})
	}
}
