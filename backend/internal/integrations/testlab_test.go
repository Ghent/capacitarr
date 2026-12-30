package integrations

import (
	"slices"
	"testing"

	"capacitarr/internal/testlab"
	"capacitarr/internal/testlab/labtest"
)

const labGB = testlab.GB

// startSonarr returns a client for a fake Sonarr with two shows on a 100 GB disk.
func startSonarr(t *testing.T) (*SonarrClient, *testlab.Lab, *testlab.Disk) {
	t.Helper()
	disk := testlab.NewDisk(100*labGB, 0)
	sonarr := testlab.Entry{Name: "sonarr", Service: testlab.NewSonarr(
		testlab.Storage{Mounts: []testlab.Mount{{Path: "/tv", Disk: disk}}},
		testlab.Show{Title: "Firefly", Year: 2002, Seasons: []testlab.Season{
			{Number: 0, Episodes: 1, EpisodeSize: labGB},
			{Number: 1, Episodes: 3, EpisodeSize: labGB},
			{Number: 2, Episodes: 4, EpisodeSize: labGB},
		}},
		testlab.Show{Title: "Firefly", Year: 2024, Seasons: []testlab.Season{{Number: 1, Episodes: 2, EpisodeSize: labGB}}},
	)}
	lab := testlab.New(sonarr)
	return NewSonarrClient(labtest.Start(t, lab)+sonarr.Path(), testlab.APIKey), lab, disk
}

// mediaSizes returns the size in GB of each item, by external ID.
func mediaSizes(t *testing.T, source MediaSource) map[string]int64 {
	t.Helper()
	items, err := source.GetMediaItems()
	if err != nil {
		t.Fatalf("GetMediaItems: %v", err)
	}
	sizes := make(map[string]int64, len(items))
	for _, item := range items {
		sizes[item.ExternalID] = item.SizeBytes / labGB
	}
	return sizes
}

func wantSizes(t *testing.T, source MediaSource, want map[string]int64) {
	t.Helper()
	got := mediaSizes(t, source)
	if len(got) != len(want) {
		t.Fatalf("media items = %v, want %v", got, want)
	}
	for id, size := range want {
		if got[id] != size {
			t.Fatalf("media items = %v, want %v", got, want)
		}
	}
}

func wantChanges(t *testing.T, lab *testlab.Lab, want int) {
	t.Helper()
	if changes := lab.Requests(testlab.Changes); len(changes) != want {
		t.Errorf("sent %d requests that change something, want %d: %+v", len(changes), want, changes)
	}
}

func TestLab_SonarrDeletesOnlyTheSeason(t *testing.T) {
	client, lab, disk := startSonarr(t)
	wantSizes(t, client, map[string]int64{"1-s1": 3, "1-s2": 4, "1": 8, "2-s1": 2, "2": 2})

	if err := client.DeleteMediaItem(MediaItem{Type: MediaTypeSeason, ExternalID: "1-s1"}, DeleteOptions{}); err != nil {
		t.Fatalf("DeleteMediaItem: %v", err)
	}

	wantSizes(t, client, map[string]int64{"1-s2": 4, "1": 5, "2-s1": 2, "2": 2})
	if _, free := disk.Space(); free != 93*labGB {
		t.Errorf("free space = %d GB, want 93", free/labGB)
	}
	wantChanges(t, lab, 1)
}

func TestLab_SonarrDeletesOnlyTheShow(t *testing.T) {
	client, lab, disk := startSonarr(t)

	if err := client.DeleteMediaItem(MediaItem{Type: MediaTypeShow, ExternalID: "1"}, DeleteOptions{}); err != nil {
		t.Fatalf("DeleteMediaItem: %v", err)
	}

	wantSizes(t, client, map[string]int64{"2-s1": 2, "2": 2})
	if _, free := disk.Space(); free != 98*labGB {
		t.Errorf("free space = %d GB, want 98", free/labGB)
	}
	wantChanges(t, lab, 2) // The files, then the show
}

func TestLab_RadarrDeletesOnlyTheMovie(t *testing.T) {
	disk := testlab.NewDisk(100*labGB, 0)
	radarr := testlab.Entry{Name: "radarr", Service: testlab.NewRadarr(
		testlab.Storage{Mounts: []testlab.Mount{{Path: "/movies", Disk: disk}}},
		testlab.Movie{Title: "Serenity", Year: 2005, Size: 10 * labGB, Collection: "Serenity Collection"},
		testlab.Movie{Title: "Serenity 2", Year: 2009, Size: 20 * labGB, Collection: "Serenity Collection"},
		testlab.Movie{Title: "Serenity", Year: 2019, Size: 30 * labGB},
	)}
	lab := testlab.New(radarr)
	url := labtest.Start(t, lab) + radarr.Path()

	client := NewRadarrClient(url, testlab.APIKey)
	items, err := client.GetMediaItems()
	if err != nil {
		t.Fatalf("GetMediaItems: %v", err)
	}
	members, err := client.ResolveCollectionMembers(items[0])
	if err != nil || len(members) != 2 {
		t.Errorf("collection has %d members (error %v), want 2", len(members), err)
	}
	if err := client.DeleteMediaItem(items[0], DeleteOptions{AddImportExclusion: true}); err != nil {
		t.Fatalf("DeleteMediaItem: %v", err)
	}

	// A client caches the movie list for one poll, so check with a new one.
	wantSizes(t, NewRadarrClient(url, testlab.APIKey), map[string]int64{"2": 20, "3": 30})
	if _, free := disk.Space(); free != 50*labGB {
		t.Errorf("free space = %d GB, want 50", free/labGB)
	}
	wantChanges(t, lab, 2) // The file, then the movie
}

// Every read that a connected *arr app gets must work against the fakes.
func TestLab_ArrMetadata(t *testing.T) {
	RegisterAllFactories()
	scenario := testlab.Scenarios()[0].Build()
	url := labtest.Start(t, scenario)
	for _, entry := range scenario.Entries() {
		client := CreateClient(entry.Type(), url+entry.Path(), testlab.APIKey)
		if err := client.(Connectable).TestConnection(); err != nil {
			t.Errorf("%s: TestConnection: %v", entry.Name, err)
		}
		if version, err := client.(VersionReporter).GetVersion(); err != nil || version == "" {
			t.Errorf("%s: GetVersion = %q, %v", entry.Name, version, err)
		}
		disks, err := client.(DiskReporter).GetDiskSpace()
		if err != nil || !slices.ContainsFunc(disks, func(d DiskSpace) bool { return d.Path == "/media" }) {
			t.Errorf("%s: GetDiskSpace = %v, %v", entry.Name, disks, err)
		}
		values := client.(RuleValueFetcher)
		for name, fetch := range map[string]func() ([]NameValue, error){
			"GetQualityProfiles": values.GetQualityProfiles, "GetTags": values.GetTags, "GetLanguages": values.GetLanguages,
		} {
			if _, err := fetch(); err != nil {
				t.Errorf("%s: %s: %v", entry.Name, name, err)
			}
		}
	}
}
