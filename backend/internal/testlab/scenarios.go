package testlab

import (
	"fmt"
	"strings"
	"time"
)

// Scenario is a predefined lab.
type Scenario struct {
	Name    string
	Summary string
	// Build returns a new lab, so that every use starts from the same state.
	Build func() *Lab
}

// Scenarios lists the predefined labs. The first is the default. Disk sizes assume
// Capacitarr's default limits: cleanup starts at 85% and stops at 75%.
func Scenarios() []Scenario {
	return []Scenario{
		{
			Name:    "shared-disk",
			Summary: "Radarr and Sonarr use one disk at /media, which is 90% full.",
			Build:   sharedDisk,
		},
		{
			Name:    "different-disks",
			Summary: "Radarr and Sonarr each have their own disk, both at /media. Only the movie disk is full (90%). See #147.",
			Build:   differentDisks,
		},
		{
			Name:    "equal-size-disks",
			Summary: "Like different-disks, but both disks have the same size, so only the free space tells them apart.",
			Build:   equalSizeDisks,
		},
		{
			Name:    "unknown-disk-size",
			Summary: "Like different-disks, but Sonarr reports its disk with a size of 0. See #249.",
			Build:   func() *Lab { return unknownShowDisk(Mount{NoSize: true}) },
		},
		{
			Name:    "unlisted-disk",
			Summary: "Like different-disks, but Sonarr does not report its disk at all. See #249.",
			Build:   func() *Lab { return unknownShowDisk(Mount{Unlisted: true}) },
		},
		{
			Name:    "three-apps",
			Summary: "Two Radarrs share a full disk (90%) and Sonarr has its own, all at /media. See #147.",
			Build:   threeApps,
		},
		{
			Name:    "nested-paths",
			Summary: "Like different-disks, but Sonarr reports its disk at /data and Radarr at /data/media, where the shows are too.",
			Build:   nestedPaths,
		},
		{
			Name:    "nested-shared-disk",
			Summary: "Like nested-paths, but both paths are on one disk, which is 90% full.",
			Build:   nestedSharedDisk,
		},
		{
			Name:    "recycle-bin",
			Summary: "Like shared-disk, but Radarr moves deleted files to a recycle bin on the same disk, which frees nothing. See #180.",
			Build:   recycleBin,
		},
		{
			Name:    "plex",
			Summary: "Like shared-disk, with a Plex that has the same movies and shows, collections, a label, and plays.",
			Build:   withPlex,
		},
	}
}

// FindScenario returns the scenario with the given name.
func FindScenario(name string) (Scenario, error) {
	var names []string
	for _, s := range Scenarios() {
		if s.Name == name {
			return s, nil
		}
		names = append(names, s.Name)
	}
	return Scenario{}, fmt.Errorf("unknown scenario %q, choose one of: %s", name, strings.Join(names, ", "))
}

func sharedDisk() *Lab {
	disk := NewDisk(1000*GB, 550*GB)
	return New(
		Entry{"radarr", NewRadarr(Storage{
			Mounts:      []Mount{{Path: "/media", Disk: disk}},
			RootFolders: []string{"/media/movies"},
		}, sampleMovies()...)},
		Entry{"sonarr", NewSonarr(Storage{
			Mounts:      []Mount{{Path: "/media", Disk: disk}},
			RootFolders: []string{"/media/tv"},
		}, sampleShows()...)},
	)
}

func recycleBin() *Lab {
	lab := sharedDisk()
	lab.SetRecycleBin("radarr", "/media/.recycle")
	return lab
}

func withPlex() *Lab {
	return New(append(sharedDisk().Entries(), Entry{"plex", NewPlex(sampleLibraries()...)})...)
}

func differentDisks() *Lab {
	movies := Storage{Mounts: []Mount{{Path: "/media", Disk: NewDisk(1000*GB, 700*GB)}}}
	shows := Storage{Mounts: []Mount{{Path: "/media", Disk: NewDisk(800*GB, 50*GB)}}}
	return New(
		Entry{"radarr", NewRadarr(movies, sampleMovies()...)},
		Entry{"sonarr", NewSonarr(shows, sampleShows()...)},
	)
}

// unknownShowDisk is differentDisks with a Sonarr that reports its disk as in mount.
func unknownShowDisk(mount Mount) *Lab {
	mount.Path, mount.Disk = "/media", NewDisk(800*GB, 50*GB)
	return New(
		Entry{"radarr", NewRadarr(Storage{Mounts: []Mount{{Path: "/media", Disk: NewDisk(1000*GB, 700*GB)}}}, sampleMovies()...)},
		Entry{"sonarr", NewSonarr(Storage{Mounts: []Mount{mount}}, sampleShows()...)},
	)
}

func equalSizeDisks() *Lab {
	movies := Storage{Mounts: []Mount{{Path: "/media", Disk: NewDisk(1000*GB, 700*GB)}}}
	shows := Storage{Mounts: []Mount{{Path: "/media", Disk: NewDisk(1000*GB, 50*GB)}}}
	return New(
		Entry{"radarr", NewRadarr(movies, sampleMovies()...)},
		Entry{"sonarr", NewSonarr(shows, sampleShows()...)},
	)
}

func threeApps() *Lab {
	movieDisk := NewDisk(1000*GB, 580*GB)
	movies := Storage{Mounts: []Mount{{Path: "/media", Disk: movieDisk}}, RootFolders: []string{"/media/movies"}}
	movies4K := Storage{Mounts: []Mount{{Path: "/media", Disk: movieDisk}}, RootFolders: []string{"/media/movies-4k"}}
	shows := Storage{Mounts: []Mount{{Path: "/media", Disk: NewDisk(800*GB, 50*GB)}}, RootFolders: []string{"/media/tv"}}
	return New(
		Entry{"radarr", NewRadarr(movies, sampleMovies()...)},
		Entry{"radarr-4k", NewRadarr(movies4K,
			Movie{Title: "Serenity", Year: 2005, Size: 80 * GB, Rating: 7.8, Added: date(2022, 1)},
			Movie{Title: "Serenity Rising", Year: 2023, Size: 40 * GB, Rating: 8.2, Added: date(2025, 12)},
		)},
		Entry{"sonarr", NewSonarr(shows, sampleShows()...)},
	)
}

func nestedPaths() *Lab {
	return nestedLab(NewDisk(1000*GB, 700*GB), NewDisk(800*GB, 50*GB))
}

func nestedSharedDisk() *Lab {
	disk := NewDisk(1000*GB, 550*GB)
	return nestedLab(disk, disk)
}

func nestedLab(movieDisk, showDisk *Disk) *Lab {
	movies := Storage{Mounts: []Mount{{Path: "/data/media", Disk: movieDisk}}, RootFolders: []string{"/data/media/movies"}}
	shows := Storage{Mounts: []Mount{{Path: "/data", Disk: showDisk}}, RootFolders: []string{"/data/media/tv"}}
	return New(
		Entry{"radarr", NewRadarr(movies, sampleMovies()...)},
		Entry{"sonarr", NewSonarr(shows, sampleShows()...)},
	)
}

// sampleMovies is 200 GB of movies: a collection, a movie outside it, and two
// movies with the same title.
func sampleMovies() []Movie {
	return []Movie{
		{Title: "Serenity", Year: 2005, Size: 60 * GB, Rating: 7.8, Added: date(2021, 3), Collection: "Serenity Collection"},
		{Title: "Serenity 2", Year: 2009, Size: 50 * GB, Rating: 6.1, Added: date(2021, 3), Collection: "Serenity Collection"},
		{Title: "Serenity", Year: 2019, Size: 40 * GB, Rating: 5.4, Added: date(2022, 8)},
		{Title: "Serenity Rising", Year: 2023, Size: 50 * GB, Rating: 8.2, Added: date(2025, 11)},
	}
}

// sampleShows is 150 GB of shows: one with specials and several seasons, and one
// with the same title.
func sampleShows() []Show {
	return []Show{
		{
			Title: "Firefly", Year: 2002, Rating: 8.9, Added: date(2020, 6), Ended: true,
			Seasons: []Season{
				{Number: 0, Episodes: 2, EpisodeSize: 5 * GB},
				{Number: 1, Episodes: 14, EpisodeSize: 5 * GB},
				{Number: 2, Episodes: 6, EpisodeSize: 5 * GB},
			},
		},
		{
			Title: "Firefly", Year: 2024, Rating: 3.2, Added: date(2024, 9),
			Seasons: []Season{{Number: 1, Episodes: 8, EpisodeSize: 5 * GB}},
		},
	}
}

// sampleLibraries has the movies and shows of sampleMovies and sampleShows. Radarr does
// not know the collection "Movie Night".
func sampleLibraries() []PlexLibrary {
	return []PlexLibrary{
		{Title: "Movies", Type: "movie", SmartCollections: []string{"All Movies"}, Items: []PlexItem{
			{Title: "Serenity", Year: 2005, TmdbID: 1001, Added: date(2021, 3), Collections: []string{"Serenity Collection", "Movie Night"}},
			{Title: "Serenity 2", Year: 2009, TmdbID: 1002, Added: date(2021, 3), Collections: []string{"Serenity Collection"}},
			{Title: "Serenity", Year: 2019, TmdbID: 1003, Added: date(2022, 8), Collections: []string{"Movie Night"}, Labels: []string{"Keep"}},
			{Title: "Serenity Rising", Year: 2023, TmdbID: 1004, Added: date(2025, 11), Plays: []PlexPlay{
				{User: "Mal", At: date(2026, 5)}, {User: "Zoe", At: date(2026, 6)},
			}},
		}},
		{Title: "Shows", Type: "show", SmartCollections: []string{"All Shows"}, Items: []PlexItem{
			{Title: "Firefly", Year: 2002, TmdbID: 3001, Added: date(2020, 6), Plays: []PlexPlay{
				{User: "Mal", At: date(2024, 1), Season: 1, Episode: 1}, {User: "Mal", At: date(2024, 2), Season: 2, Episode: 1},
			}},
			{Title: "Firefly", Year: 2024, TmdbID: 3002, Added: date(2024, 9)},
		}},
	}
}

func date(year int, month time.Month) time.Time {
	return time.Date(year, month, 1, 12, 0, 0, 0, time.UTC)
}
