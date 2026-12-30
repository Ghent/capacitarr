package poller

import (
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
	"capacitarr/internal/services"
)

const (
	testRadarr uint = 1
	testSonarr uint = 2
)

func reportedMounts(sizes map[string]int64) map[string]integrations.DiskSpace {
	mounts := make(map[string]integrations.DiskSpace, len(sizes))
	for path, total := range sizes {
		mounts[path] = integrations.DiskSpace{Path: path, TotalBytes: total, FreeBytes: total / 2}
	}
	return mounts
}

// groupsAt returns a disk group per mount path, all used by Radarr.
func groupsAt(paths ...string) []services.DiskGroupWithIntegrations {
	groups := make([]services.DiskGroupWithIntegrations, len(paths))
	for i, path := range paths {
		groups[i].MountPath = path
		groups[i].DiskNumber = 1
		groups[i].Integrations = []services.IntegrationInfo{{ID: testRadarr}}
	}
	return groups
}

func TestAssignDisks(t *testing.T) {
	media := db.DiskID{MountPath: "/data/media", Number: 1}
	radarrMounts := reportedMounts(map[string]int64{"/data/media": 1000})
	folders := map[uint][]string{testRadarr: {"/data/media/movies"}, testSonarr: {"/data/media/tv"}}

	tests := []struct {
		name    string
		fetched fetchResult
		groups  []services.DiskGroupWithIntegrations
		choices db.DiskChoices
		// want maps each disk to the total that each integration on it has there.
		want map[db.DiskID]map[uint]int64
	}{
		{
			name: "own numbers at a nested path",
			fetched: fetchResult{rootFolders: folders, mounts: map[uint]map[string]integrations.DiskSpace{
				testRadarr: radarrMounts, testSonarr: reportedMounts(map[string]int64{"/data": 800}),
			}},
			want: map[db.DiskID]map[uint]int64{media: {testRadarr: 1000, testSonarr: 800}},
		},
		{
			name: "only an item is under the nested path",
			fetched: fetchResult{
				rootFolders: map[uint][]string{testRadarr: {"/data/media/movies"}, testSonarr: {"/data"}},
				allItems:    []integrations.MediaItem{{IntegrationID: testSonarr, Path: "/data/media/tv/Firefly"}},
				mounts: map[uint]map[string]integrations.DiskSpace{
					testRadarr: radarrMounts, testSonarr: reportedMounts(map[string]int64{"/data": 800}),
				},
			},
			want: map[db.DiskID]map[uint]int64{
				media:                           {testRadarr: 1000, testSonarr: 800},
				{MountPath: "/data", Number: 1}: {testSonarr: 800},
			},
		},
		{
			name: "no own mount for the path",
			fetched: fetchResult{rootFolders: folders, mounts: map[uint]map[string]integrations.DiskSpace{
				testRadarr: radarrMounts, testSonarr: reportedMounts(map[string]int64{"/config": 5}),
			}},
			want: map[db.DiskID]map[uint]int64{media: {testRadarr: 1000, testSonarr: 0}},
		},
		{
			name: "a chosen disk is measured from the own mount",
			fetched: fetchResult{rootFolders: folders, mounts: map[uint]map[string]integrations.DiskSpace{
				testRadarr: radarrMounts, testSonarr: reportedMounts(map[string]int64{"/data": 800}),
			}},
			choices: db.DiskChoices{"/data/media": {testRadarr: 1, testSonarr: 2}},
			want: map[db.DiskID]map[uint]int64{
				media:                                 {testRadarr: 1000},
				{MountPath: "/data/media", Number: 2}: {testSonarr: 800},
			},
		},
		{
			name: "a choice keeps the path while the other integration is offline",
			fetched: fetchResult{rootFolders: map[uint][]string{testSonarr: {"/data/media/tv"}}, mounts: map[uint]map[string]integrations.DiskSpace{
				testSonarr: reportedMounts(map[string]int64{"/data": 800}),
			}},
			choices: db.DiskChoices{"/data/media": {testRadarr: 1, testSonarr: 2}},
			want:    map[db.DiskID]map[uint]int64{{MountPath: "/data/media", Number: 2}: {testSonarr: 800}},
		},
		{
			name: "a path that a reachable integration no longer reports is dropped",
			fetched: fetchResult{
				rootFolders: map[uint][]string{testRadarr: {"/movies"}, testSonarr: {"/data/media/tv"}},
				mounts: map[uint]map[string]integrations.DiskSpace{
					testRadarr: reportedMounts(map[string]int64{"/movies": 1000}), testSonarr: reportedMounts(map[string]int64{"/data": 800}),
				},
			},
			groups: groupsAt("/data/media"),
			want: map[db.DiskID]map[uint]int64{
				{MountPath: "/movies", Number: 1}: {testRadarr: 1000},
				{MountPath: "/data", Number: 1}:   {testSonarr: 800},
			},
		},
		{
			name: "an offline integration elsewhere does not hide the root mount",
			fetched: fetchResult{rootFolders: map[uint][]string{testSonarr: {"/tv"}}, mounts: map[uint]map[string]integrations.DiskSpace{
				testSonarr: reportedMounts(map[string]int64{"/": 800}),
			}},
			groups: groupsAt("/movies"),
			want:   map[db.DiskID]map[uint]int64{{MountPath: "/", Number: 1}: {testSonarr: 800}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := assignDisks(tt.fetched, tt.groups, tt.choices)
			if len(got.disks) != len(tt.want) || len(got.undecided) != 0 {
				t.Errorf("disks = %+v, undecided = %+v, want %d disks", got.disks, got.undecided, len(tt.want))
			}
			for disk, readings := range tt.want {
				if len(got.readings[disk]) != len(readings) || got.disks[disk].Path != disk.MountPath {
					t.Errorf("%s: disk = %+v, readings = %+v", disk, got.disks[disk], got.readings[disk])
				}
				for id, total := range readings {
					if r, ok := got.readings[disk][id]; !ok || r.TotalBytes != total {
						t.Errorf("%s: integration %d reads %+v (found %v), want a total of %d", disk, id, r, ok, total)
					}
				}
			}
		})
	}
}
