package services

import (
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
)

func TestPauseReason(t *testing.T) {
	bins := []db.RecycleBin{{Name: "Radarr"}, {Name: "Sonarr"}, {Name: "Lidarr", Unknown: true}}
	stuck := []db.StuckDeletion{{MediaName: "Serenity"}, {MediaName: "Firefly - Season 1"}, {MediaName: "Firefly - Season 2"}}
	missing := []db.MissingData{{Name: "Seerr", Kind: integrations.EnrichCapRequestData}, {Name: "Radarr", Kind: integrations.DataMedia}}

	for name, tt := range map[string]struct {
		group db.DiskGroup
		want  string
	}{
		"not paused":       {db.DiskGroup{}, ""},
		"unknown disks":    {db.DiskGroup{AwaitingDiskChoice: true}, "it is unclear which disk each app uses"},
		"a stuck deletion": {db.DiskGroup{StuckDeletions: stuck[:1]}, `it is unclear whether the files of "Serenity" were deleted`},
		"stuck deletions":  {db.DiskGroup{StuckDeletions: stuck}, `it is unclear whether the files of "Serenity" and 2 more were deleted`},
		"recycle bins":     {db.DiskGroup{RecycleBins: bins}, "the recycle bin is on in Radarr, Sonarr, and the recycle bin setting could not be read from Lidarr"},
		"missing data":     {db.DiskGroup{MissingData: missing}, "data that protects media is missing: requests from Seerr, library from Radarr"},
		"more than one":    {db.DiskGroup{AwaitingDiskChoice: true, RecycleBins: bins[:1]}, "it is unclear which disk each app uses, and the recycle bin is on in Radarr"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := PauseReason(tt.group); got != tt.want {
				t.Errorf("PauseReason() = %q, want %q", got, tt.want)
			}
		})
	}
}
