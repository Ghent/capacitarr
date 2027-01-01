package poller

import (
	"slices"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
	"capacitarr/internal/services"
	"capacitarr/internal/testlab"
)

// spreadCollection is a lab whose only collection is on two disks. The first one is 90%
// full and the second one is not.
type spreadCollection struct {
	p             *Poller
	reg           *services.Registry
	lab           *testlab.Lab
	full, notFull db.DiskGroup
}

// setUpSpreadCollection turns on collection deletion and gives each disk its mode.
func setUpSpreadCollection(t *testing.T, fullMode, notFullMode string) spreadCollection {
	t.Helper()
	lab := testlab.New(testlab.Entry{Name: "radarr", Service: testlab.NewRadarr(
		testlab.Storage{
			Mounts: []testlab.Mount{
				{Path: "/movies", Disk: testlab.NewDisk(100*testlab.GB, 50*testlab.GB)},
				{Path: "/movies-4k", Disk: testlab.NewDisk(200*testlab.GB, 50*testlab.GB)},
			},
			RootFolders: []string{"/movies", "/movies-4k"},
		},
		testlab.Movie{Title: "Serenity", Year: 2005, Size: 40 * testlab.GB, RootFolder: "/movies", Collection: "Serenity Collection"},
		testlab.Movie{Title: "Serenity 2", Year: 2009, Size: 30 * testlab.GB, RootFolder: "/movies-4k", Collection: "Serenity Collection"},
	)})
	p, reg := connectLab(t, lab, db.ModeDryRun)
	if err := reg.DB.Model(&db.IntegrationConfig{}).Where("name = ?", "radarr").Update("collection_deletion", true).Error; err != nil {
		t.Fatal(err)
	}
	p.poll() // Finds the disks
	waitForEmptyQueue(t, reg)

	s := spreadCollection{p: p, reg: reg, lab: lab}
	groups, err := reg.DiskGroup.List()
	if err != nil || len(groups) != 2 {
		t.Fatalf("disk groups = %+v (error %v), want 2", groups, err)
	}
	for _, group := range groups {
		group.Mode = notFullMode
		if group.MountPath == "/movies" {
			group.Mode = fullMode
		}
		updates := map[string]any{"mode": group.Mode}
		if group.Mode == db.ModeSunset {
			updates["sunset_pct"], updates["threshold_pct"] = 60, 95 // Not critically full
		}
		if err := reg.DB.Model(&group).Updates(updates).Error; err != nil {
			t.Fatal(err)
		}
		if group.MountPath == "/movies" {
			s.full = group
		} else {
			s.notFull = group
		}
	}
	return s
}

func (s spreadCollection) deletions() int { return len(s.lab.Requests(testlab.Changes)) }

func TestLab_CollectionIsKeptIfAnotherDiskDoesNotAllowTheDeletion(t *testing.T) {
	setMode := func(mode string) func(*testing.T, spreadCollection) {
		return func(t *testing.T, s spreadCollection) {
			if err := s.reg.DB.Model(&s.notFull).Update("mode", mode).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	tests := []struct {
		name   string
		forbid func(*testing.T, spreadCollection)
	}{
		{"dry-run", setMode(db.ModeDryRun)},
		{"approval", setMode(db.ModeApproval)},
		{"sunset", setMode(db.ModeSunset)},
		{"paused", func(t *testing.T, s spreadCollection) {
			if err := s.reg.DB.Model(&s.notFull).Update("awaiting_disk_choice", true).Error; err != nil {
				t.Fatal(err)
			}
		}},
		{"snoozed there", func(t *testing.T, s spreadCollection) {
			radarr := integrationNamed(t, s.reg, "radarr").ID
			if _, err := s.reg.Approval.CreateSnoozedEntry("Serenity 2", "movie", radarr, "2", &s.notFull.ID, 24); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := setUpSpreadCollection(t, db.ModeAuto, db.ModeAuto)
			tt.forbid(t, s)
			s.p.poll()
			waitForEmptyQueue(t, s.reg)
			if n := s.deletions(); n != 0 {
				t.Errorf("sent %d deletions, want the whole collection to be kept: %+v", n, s.lab.Requests(testlab.Changes))
			}
		})
	}
}

func TestLab_CollectionOnTwoAutomaticDisksIsDeleted(t *testing.T) {
	s := setUpSpreadCollection(t, db.ModeAuto, db.ModeAuto)
	s.p.poll()
	waitForEmptyQueue(t, s.reg)

	// Each deletion belongs to the disk that the movie was on.
	entries, err := s.reg.AuditLog.ListRecent(100)
	if err != nil {
		t.Fatal(err)
	}
	deletedFrom := map[string]uint{}
	for _, e := range entries {
		if e.Action == db.ActionDeleted {
			deletedFrom[e.MediaName] = *e.DiskGroupID
		}
	}
	if len(deletedFrom) != 2 || deletedFrom["Serenity"] != s.full.ID || deletedFrom["Serenity 2"] != s.notFull.ID {
		t.Errorf("deleted from disk groups %v, want Serenity from %d and Serenity 2 from %d", deletedFrom, s.full.ID, s.notFull.ID)
	}
}

// Each movie waits in the queue of its own disk. The disk that is not full must not
// clear the movie that is only there because of the other disk.
func TestLab_CollectionOnTwoApprovalDisks(t *testing.T) {
	s := setUpSpreadCollection(t, db.ModeApproval, db.ModeApproval)
	for range 3 { // The order in which a run evaluates the disks is random
		s.p.poll()
		for _, group := range []db.DiskGroup{s.full, s.notFull} {
			items, err := s.reg.Approval.ListQueue(db.StatusPending, 100, &group.ID)
			if err != nil || len(items) != 1 {
				t.Fatalf("%s has the approval items %+v (error %v), want 1", group.MountPath, items, err)
			}
		}
	}
	if _, err := s.reg.Approval.ExecuteGroupApproval("Serenity Collection", services.ExecuteApprovalDeps{Deletion: s.reg.Deletion}); err != nil {
		t.Fatal(err)
	}
	waitForEmptyQueue(t, s.reg)
	if a := actions(t, s.reg); a[db.ActionDeleted] != 2 {
		t.Errorf("audit log = %v, want both movies deleted", a)
	}
}

func TestLab_CollectionOnTwoSunsetDisks(t *testing.T) {
	s := setUpSpreadCollection(t, db.ModeSunset, db.ModeSunset)
	for range 3 {
		s.p.poll()
	}
	var holds []db.SunsetQueueItem
	if err := s.reg.DB.Order("media_name").Find(&holds).Error; err != nil {
		t.Fatal(err)
	}
	if len(holds) != 2 || holds[0].DiskGroupID != s.full.ID || holds[1].DiskGroupID != s.notFull.ID {
		t.Errorf("sunset items = %+v, want one for each disk", holds)
	}
}

// Collections of a server that has collection deletion turned off do not count, even if
// another server has one with the same name (#209).
func TestLab_CollectionsOfAServerThatIsOffAreIgnored(t *testing.T) {
	const radarrs = "Serenity Collection" // Radarr has Serenity and Serenity 4 in it
	for _, tt := range []struct {
		name       string
		collection string
		on, off    []int // Movies in the collection of each server
		keep       string
		want       []string
	}{
		{name: "same name", collection: "Favorites", on: []int{1}, off: []int{2}, want: []string{"Serenity"}},
		{name: "a movie in both", collection: "Favorites", on: []int{1, 3}, off: []int{2, 3}, want: []string{"Serenity", "Serenity 3"}},
		{name: "a name that Radarr knows", collection: radarrs, on: []int{1, 2}, want: []string{"Serenity", "Serenity 2"}},
		{name: "a protected movie on the server that is off", collection: "Favorites", on: []int{1, 3}, off: []int{1, 2}, keep: "Serenity 2", want: []string{"Serenity", "Serenity 3"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := setUpSkipLab(t, db.ModeAuto, false)
			for kind, movies := range map[string][]int{"plex": tt.on, "jellyfin": tt.off} {
				server := &fakeMediaServer{name: tt.collection}
				for _, id := range movies {
					server.collection = append(server.collection, integrations.NewTMDbKey(integrations.MediaTypeMovie, 1000+id))
				}
				config := addService(t, s.reg, kind, server)
				if err := s.reg.DB.Model(&config).Update("collection_deletion", kind == "plex").Error; err != nil {
					t.Fatal(err)
				}
			}
			if tt.keep != "" {
				addMovieRule(t, s.reg, "title", "==", tt.keep, "always_keep")
			}
			for range 2 { // The second run must not add more
				s.run(t)
				s.wantSelected(t, tt.want...)
			}
		})
	}
}

// Before the first run, queued deletions are checked against a library that the preview
// loads. It must know every server that has a collection, as a run does.
func TestLab_PreviewKnowsEveryServerOfACollection(t *testing.T) {
	const collection = "Serenity Collection"
	_, reg := connectLab(t, testlab.New(testlab.Entry{Name: "radarr", Service: testlab.NewRadarr(
		testlab.Storage{Mounts: []testlab.Mount{{Path: "/movies", Disk: testlab.NewDisk(100*testlab.GB, 0)}}},
		testlab.Movie{Title: "Serenity", Year: 2005, Size: testlab.GB, Collection: collection},
	)}), db.ModeDryRun)
	plex := addService(t, reg, "plex", &fakeMediaServer{name: collection, collection: []integrations.TMDbKey{
		integrations.NewTMDbKey(integrations.MediaTypeMovie, 1001),
	}})
	library, err := reg.Preview.Library()
	if err != nil || len(library.Items) != 1 {
		t.Fatalf("library = %+v (error %v), want one movie", library, err)
	}
	want := []uint{integrationNamed(t, reg, "radarr").ID, plex.ID}
	if got := library.Items[0].CollectionSources[collection]; !slices.Equal(got, want) {
		t.Errorf("servers = %v, want %v", got, want)
	}
}
