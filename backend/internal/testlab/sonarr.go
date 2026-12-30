package testlab

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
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
			series.Seasons = append(series.Seasons, sonarrSeason{
				SeasonNumber: season.Number,
				Monitored:    season.Number > 0,
				Statistics:   sonarrStatistics{TotalEpisodeCount: season.Episodes},
			})
			for range season.Episodes {
				s.disk(series.Path).store(season.EpisodeSize)
				s.files = append(s.files, sonarrEpisodeFile{
					ID: len(s.files) + 1, SeriesID: id, SeasonNumber: season.Number,
					Size: season.EpisodeSize, DateAdded: series.Added,
				})
			}
		}
		s.series = append(s.series, series)
	}
	return s
}

// listSeries counts the files on every request, so it always matches them. As in
// Sonarr, a season stays listed when its files are gone.
func (s *Sonarr) listSeries(*http.Request) (any, error) {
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
	return list, nil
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

// deleteFiles deletes exactly the given files. If any is missing it deletes none,
// because Sonarr looks them all up first.
func (s *Sonarr) deleteFiles(r *http.Request) (any, error) {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return nil, apiError{http.StatusUnsupportedMediaType, "Unsupported Media Type"}
	}
	var body struct {
		EpisodeFileIDs []int `json:"episodeFileIds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return nil, apiError{http.StatusBadRequest, err.Error()}
	}
	if len(body.EpisodeFileIDs) == 0 {
		return nil, apiError{http.StatusBadRequest, "Sequence contains no elements"}
	}
	selected := func(f sonarrEpisodeFile) bool { return slices.Contains(body.EpisodeFileIDs, f.ID) }
	found := 0
	for _, f := range s.files {
		if selected(f) {
			found++
		}
	}
	if found != len(body.EpisodeFileIDs) {
		return nil, fmt.Errorf("Expected query to return %d rows but returned %d", len(body.EpisodeFileIDs), found) //nolint:staticcheck,revive // Sonarr's message
	}
	s.removeFiles(selected)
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
	inSeries := func(f sonarrEpisodeFile) bool { return f.SeriesID == id }
	if withFiles {
		s.removeFiles(inSeries)
	} else {
		s.files = slices.DeleteFunc(s.files, inSeries)
	}
	s.series = slices.Delete(s.series, i, i+1)
	return nil, nil
}

// removeFiles deletes files and frees their space.
func (s *Sonarr) removeFiles(selected func(sonarrEpisodeFile) bool) {
	for _, f := range s.files {
		if selected(f) {
			i := slices.IndexFunc(s.series, func(series sonarrSeries) bool { return series.ID == f.SeriesID })
			s.disk(s.series[i].Path).remove(f.Size)
		}
	}
	s.files = slices.DeleteFunc(s.files, selected)
}
