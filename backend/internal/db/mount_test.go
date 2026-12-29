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
