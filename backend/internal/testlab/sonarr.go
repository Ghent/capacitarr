package testlab

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// Show describes a show in a fake Sonarr.
type Show struct {
	Title      string
	Year       int
	Rating     float64
	Added      time.Time
	Ended      bool
	Seasons    []Season
	RootFolder string // The default is the first one
}

// Season describes a season with one file per episode. Season 0 is the specials.
type Season struct {
	Number      int
	Episodes    int
	EpisodeSize int64
	Imported    time.Time // The default is when the show was added
}

// Sonarr is a fake Sonarr.
type Sonarr struct {
	*arr
	series []sonarrSeries
	files  []sonarrEpisodeFile
}

type sonarrSeries struct {
	ID               int              `json:"id"`
	Title            string           `json:"title"`
	Year             int              `json:"year"`
	TvdbID           int              `json:"tvdbId"`
	TmdbID           int              `json:"tmdbId"`
	Path             string           `json:"path"`
	Monitored        bool             `json:"monitored"`
	Status           string           `json:"status"`
	Genres           []string         `json:"genres"`
	Tags             []int            `json:"tags"`
	QualityProfileID int              `json:"qualityProfileId"`
	Added            string           `json:"added"`
	Images           []any            `json:"images"`
	OriginalLanguage language         `json:"originalLanguage"`
	Ratings          rating           `json:"ratings"`
	Statistics       sonarrStatistics `json:"statistics"`
	Seasons          []sonarrSeason   `json:"seasons"`
}

type sonarrSeason struct {
	SeasonNumber int              `json:"seasonNumber"`
	Monitored    bool             `json:"monitored"`
	Statistics   sonarrStatistics `json:"statistics"`
}

type sonarrStatistics struct {
	SeasonCount       int   `json:"seasonCount,omitempty"` // Only set for a series
	EpisodeFileCount  int   `json:"episodeFileCount"`
	EpisodeCount      int   `json:"episodeCount"`
	TotalEpisodeCount int   `json:"totalEpisodeCount"`
	SizeOnDisk        int64 `json:"sizeOnDisk"`
}

type sonarrEpisodeFile struct {
	ID           int    `json:"id"`
	SeriesID     int    `json:"seriesId"`
	SeasonNumber int    `json:"seasonNumber"`
	Size         int64  `json:"size"`
	DateAdded    string `json:"dateAdded"`
}

// NewSonarr creates a fake Sonarr and stores the shows on its disks. Shows get IDs
// from 1 in the given order, and so do episode files.
func NewSonarr(storage Storage, shows ...Show) *Sonarr {
	s := &Sonarr{arr: newArr("sonarr", "/api/v3", "4.0.0.0", storage)}
	s.handle("GET", "/series", s.listSeries)
	s.handle("GET", "/series/{id}", s.getSeries)
	s.handle("DELETE", "/series/{id}", s.deleteSeries)
	s.handle("GET", "/episodefile", s.listFiles)
	s.handle("DELETE", "/episodefile/bulk", s.deleteFiles)

	for i, show := range shows {
		id := i + 1
		status := "continuing"
		if show.Ended {
			status = "ended"
		}
		series := sonarrSeries{
			ID: id, Title: show.Title, Year: show.Year, TvdbID: 2000 + id, TmdbID: 3000 + id,
			Path:             s.itemPath(show.RootFolder, show.Title, show.Year),
			Monitored:        true,
			Status:           status,
			Genres:           []string{"Science Fiction"},
			Tags:             []int{},
			QualityProfileID: qualityProfileID,
			Added:            timestamp(show.Added),
			Images:           []any{},
			OriginalLanguage: english,
			Ratings:          rating{Votes: 1000, Value: show.Rating},
		}
		for _, season := range show.Seasons {
			imported := series.Added
			if !season.Imported.IsZero() {
				imported = timestamp(season.Imported)
			}
			series.Seasons = append(series.Seasons, sonarrSeason{
				SeasonNumber: season.Number,
				Monitored:    season.Number > 0,
				Statistics:   sonarrStatistics{TotalEpisodeCount: season.Episodes},
			})
			for range season.Episodes {
				s.disk(series.Path).store(season.EpisodeSize)
				s.files = append(s.files, sonarrEpisodeFile{
					ID: len(s.files) + 1, SeriesID: id, SeasonNumber: season.Number,
					Size: season.EpisodeSize, DateAdded: imported,
				})
			}
		}
		s.series = append(s.series, series)
	}
	return s
}

func (s *Sonarr) listSeries(*http.Request) (any, error) { return s.withStatistics(), nil }

func (s *Sonarr) getSeries(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	for _, series := range s.withStatistics() {
		if series.ID == id {
			return series, nil
		}
	}
	return nil, apiError{http.StatusNotFound, fmt.Sprintf("Series with ID %d does not exist", id)}
}

// withStatistics counts the files on every request, so it always matches them. As in
// Sonarr, a season stays listed when its files are gone.
func (s *Sonarr) withStatistics() []sonarrSeries {
	list := make([]sonarrSeries, len(s.series))
	for i, series := range s.series {
		series.Seasons = slices.Clone(series.Seasons)
		for j := range series.Seasons {
			season := &series.Seasons[j]
			for _, f := range s.files {
				if f.SeriesID == series.ID && f.SeasonNumber == season.SeasonNumber {
					season.Statistics.EpisodeFileCount++
					season.Statistics.EpisodeCount++
					season.Statistics.SizeOnDisk += f.Size
				}
			}
			total := &series.Statistics
			total.EpisodeFileCount += season.Statistics.EpisodeFileCount
			total.EpisodeCount += season.Statistics.EpisodeCount
			total.TotalEpisodeCount += season.Statistics.TotalEpisodeCount
			total.SizeOnDisk += season.Statistics.SizeOnDisk
			if season.SeasonNumber > 0 {
				total.SeasonCount++
			}
		}
		list[i] = series
	}
	return list
}

// listFiles lists the files of a whole series. Sonarr has no season filter and
// ignores parameters it does not know, and so does this.
func (s *Sonarr) listFiles(r *http.Request) (any, error) {
	query := r.URL.Query()
	if query.Has("episodeFileIds") {
		return nil, apiError{http.StatusNotImplemented, "testlab: episodeFileIds is not implemented"}
	}
	if !query.Has("seriesId") {
		return nil, apiError{http.StatusBadRequest, "seriesId or episodeFileIds must be provided"}
	}
	id, err := strconv.Atoi(query.Get("seriesId"))
	if err != nil {
		return nil, apiError{http.StatusBadRequest, "The value is not valid for seriesId."}
	}
	if !slices.ContainsFunc(s.series, func(series sonarrSeries) bool { return series.ID == id }) {
		return nil, apiError{http.StatusNotFound, fmt.Sprintf("Series with ID %d does not exist", id)}
	}
	files := []sonarrEpisodeFile{}
	for _, f := range s.files {
		if f.SeriesID == id {
			files = append(files, f)
		}
	}
	return files, nil
}

// deleteFiles deletes exactly the given files, and answers when they are gone. If any
// is missing it deletes none, because Sonarr looks them all up first. If one cannot be
// deleted, it and the ones after it stay listed.
func (s *Sonarr) deleteFiles(r *http.Request) (any, error) {
	ids, err := fileIDs(r, "episodeFileIds")
	if err != nil {
		return nil, err
	}
	var selected []sonarrEpisodeFile
	for _, f := range s.files {
		if slices.Contains(ids, f.ID) {
			selected = append(selected, f)
		}
	}
	if len(selected) != len(ids) {
		return nil, fmt.Errorf("Expected query to return %d rows but returned %d", len(ids), len(selected)) //nolint:staticcheck,revive // Sonarr's message
	}
	path := ""
	for _, series := range s.series {
		if series.ID == selected[0].SeriesID {
			path = series.Path
		}
	}
	for _, f := range selected {
		if err := s.waitForDisk(path); err != nil {
			return nil, apiError{http.StatusInternalServerError, "Unable to delete episode file"}
		}
		// Another request may have deleted it in the meantime.
		if i := slices.Index(s.files, f); i >= 0 {
			if err := s.discard(path, f.Size); err != nil {
				return nil, apiError{http.StatusInternalServerError, "Unable to delete episode file"}
			}
			s.files = slices.Delete(s.files, i, i+1)
		}
	}
	return struct{}{}, nil
}

// deleteSeries removes the series, and its files only if asked. As in Sonarr, an
// unknown ID is a 500, not a 404.
func (s *Sonarr) deleteSeries(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	withFiles, err := queryBool(r, "deleteFiles")
	if err != nil {
		return nil, err
	}
	if _, err := queryBool(r, "addImportListExclusion"); err != nil {
		return nil, err
	}
	i := slices.IndexFunc(s.series, func(series sonarrSeries) bool { return series.ID == id })
	if i < 0 {
		return nil, fmt.Errorf("Expected query to return 1 rows but returned 0") //nolint:staticcheck,revive // Sonarr's message
	}
	var sizes []int64
	s.files = slices.DeleteFunc(s.files, func(f sonarrEpisodeFile) bool {
		if f.SeriesID == id {
			sizes = append(sizes, f.Size)
		}
		return f.SeriesID == id
	})
	path := s.series[i].Path
	s.series = slices.Delete(s.series, i, i+1)
	if withFiles {
		s.deleteFolder(path, sizes)
	}
	return nil, nil
}
