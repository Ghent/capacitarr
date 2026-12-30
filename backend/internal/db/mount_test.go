package db_test

import (
	"testing"

	"capacitarr/internal/db"
)

func TestBestMount(t *testing.T) {
	nested := []string{"/media", "/media/tv", "/mnt/archive/"}
	for name, tt := range map[string]struct {
		path   string
		mounts []string
		want   string // empty means no match
	}{
		"broad mount":                  {"/media/movies/Serenity", nested, "/media"},
		"nested mount wins":            {"/media/tv/Firefly", nested, "/media/tv"},
		"whole directory names only":   {"/media/tv2/Firefly", nested, "/media"},
		"similar name, no other mount": {"/media/tv2/Firefly", []string{"/media/tv"}, ""},
		"mount with trailing slash":    {"/mnt/archive/Firefly", nested, "/mnt/archive/"},
		"path is the mount":            {"/media/tv", nested, "/media/tv"},
		"root holds everything":        {"/movies/Serenity", []string{"/"}, "/"},
		"root is the last choice":      {"/media/tv/Firefly", []string{"/", "/media"}, "/media"},
		"windows paths":                {`H:\Movies\Serenity`, []string{`D:\`, `H:\Movies`}, `H:\Movies`},
		"no match":                     {"/elsewhere/Firefly", nested, ""},
		"no path":                      {"", []string{"/"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := db.BestMount(tt.path, tt.mounts)
			if got != tt.want || ok != (tt.want != "") {
				t.Errorf("BestMount(%q) = %q, %v, want %q", tt.path, got, ok, tt.want)
			}
		})
	}
}

func TestDiskLayout_DiskOf(t *testing.T) {
	const radarr, radarr4K, sonarr = 1, 2, 3
	disk := func(path string, number int) db.DiskID { return db.DiskID{MountPath: path, Number: number} }
	shared := []db.DiskID{disk("/media", 1), disk("/media/tv", 1)}
	split := []db.DiskID{disk("/media", 1), disk("/media", 2), disk("/", 1)}
	choices := db.DiskChoices{"/media": {radarr: 1, sonarr: 2}}

	for name, tt := range map[string]struct {
		disks       []db.DiskID
		choices     db.DiskChoices
		integration uint
		path        string
		want        db.DiskID
		ok          bool
	}{
		"shared without choices":     {shared, nil, sonarr, "/media/Firefly", disk("/media", 1), true},
		"nested mount wins":          {shared, nil, sonarr, "/media/tv/Firefly", disk("/media/tv", 1), true},
		"confirmed as shared":        {shared, db.DiskChoices{"/media": {radarr: 1}}, sonarr, "/media/Firefly", disk("/media", 1), true},
		"first disk":                 {split, choices, radarr, "/media/Serenity", disk("/media", 1), true},
		"second disk":                {split, choices, sonarr, "/media/Firefly", disk("/media", 2), true},
		"no choice on a split path":  {split, choices, radarr4K, "/media/Serenity", disk("/media", 0), false},
		"own disk is offline":        {[]db.DiskID{disk("/media", 1), disk("/", 1)}, choices, sonarr, "/media/Firefly", disk("/media", 2), false},
		"choices are for one path":   {split, choices, sonarr, "/tv/Firefly", disk("/", 1), true},
		"only a second disk is left": {[]db.DiskID{disk("/media", 2)}, db.DiskChoices{"/media": {sonarr: 2}}, radarr, "/media/Serenity", disk("/media", 0), false},
		"not on any mount":           {shared, choices, sonarr, "/elsewhere/Firefly", db.DiskID{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			layout := db.DiskLayout{Disks: tt.disks, Choices: tt.choices}
			if got, ok := layout.DiskOf(tt.integration, tt.path); got != tt.want || ok != tt.ok {
				t.Errorf("DiskOf = %v, %v, want %v, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

// If an app's disk cannot be read, nothing shows whether it shares the disk.
func TestDiskLayout_UnmeasuredIntegration(t *testing.T) {
	media := db.DiskID{MountPath: "/media", Number: 1}
	layout := db.DiskLayout{Disks: []db.DiskID{media}, Unmeasured: map[uint]bool{3: true}}
	if disk, ok := layout.DiskOf(3, "/media/Firefly"); ok {
		t.Errorf("unconfirmed integration: DiskOf = %v, want none", disk)
	}
	layout.Choices = db.DiskChoices{"/media": {3: 1}}
	if disk, ok := layout.DiskOf(3, "/media/Firefly"); !ok || disk != media {
		t.Errorf("confirmed integration: DiskOf = %v, %v, want %v", disk, ok, media)
	}
}
