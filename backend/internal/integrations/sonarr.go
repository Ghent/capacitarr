package integrations

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// SonarrClient implements Connectable, MediaSource, DiskReporter, MediaDeleter, and RuleValueFetcher for Sonarr v3 API.
// Shared *arr methods (TestConnection, GetDiskSpace, GetRootFolders, GetQualityProfiles, GetTags, GetLanguages)
// are provided by the embedded arrBaseClient.
type SonarrClient struct {
	arrBaseClient
}

// NewSonarrClient creates a new Sonarr TV series management API client.
func NewSonarrClient(url, apiKey string) *SonarrClient {
	return &SonarrClient{
		arrBaseClient: newArrBaseClient(url, apiKey, "/api/v3"),
	}
}

// sonarrSeries maps the Sonarr series API response
type sonarrSeries struct {
	ID               int         `json:"id"`
	Title            string      `json:"title"`
	Year             int         `json:"year"`
	TmdbID           int         `json:"tmdbId"`
	Path             string      `json:"path"`
	Monitored        bool        `json:"monitored"`
	Status           string      `json:"status"` // continuing, ended
	Genres           []string    `json:"genres"`
	Tags             []int       `json:"tags"`
	QualityProfileID int         `json:"qualityProfileId"`
	Added            string      `json:"added"`
	Images           []arrImage  `json:"images"`
	OriginalLanguage arrLanguage `json:"originalLanguage"`
	Ratings          struct {
		Value float64 `json:"value"`
	} `json:"ratings"`
	Statistics struct {
		SizeOnDisk   int64 `json:"sizeOnDisk"`
		SeasonCount  int   `json:"seasonCount"`
		EpisodeCount int   `json:"episodeCount"`
	} `json:"statistics"`
	Seasons []sonarrSeason `json:"seasons"`
}

type sonarrSeason struct {
	SeasonNumber int  `json:"seasonNumber"`
	Monitored    bool `json:"monitored"`
	Statistics   struct {
		SizeOnDisk        int64 `json:"sizeOnDisk"`
		EpisodeFileCount  int   `json:"episodeFileCount"`
		TotalEpisodeCount int   `json:"totalEpisodeCount"`
	} `json:"statistics"`
}

// sonarrEpisodeFile maps the relevant fields from Sonarr's /api/v3/episodefile endpoint.
// The dateAdded field represents when the episode file was actually imported/downloaded.
type sonarrEpisodeFile struct {
	ID           int    `json:"id"`
	SeriesID     int    `json:"seriesId"`
	SeasonNumber int    `json:"seasonNumber"`
	DateAdded    string `json:"dateAdded"`
}

func sonarrParseEpisodeFiles(body []byte) ([]sonarrEpisodeFile, error) {
	var files []sonarrEpisodeFile
	if err := json.Unmarshal(body, &files); err != nil {
		return nil, err
	}
	return files, nil
}

// sonarrFetchEpisodeFileDates fetches episode files for a series and returns
// a map of seasonNumber → max(dateAdded) for that season. This gives accurate
// per-season "time in library" dates based on when files were actually imported,
// rather than when the show was added to Sonarr.
//
// This takes one request per series because Sonarr has no way to list files for
// the whole library: it returns 400 without a seriesId or episodeFileIds.
//
// Do not use the date of the show if this fails. A new season would look as old as its
// show, and no rule for new media would protect it.
func sonarrFetchEpisodeFileDates(doRequest func(string) ([]byte, error), seriesID int) (map[int]time.Time, error) {
	endpoint := fmt.Sprintf("/api/v3/episodefile?seriesId=%d", seriesID)
	body, err := doRequest(endpoint)
	if err != nil {
		return nil, fmt.Errorf("list the episode files of series %d: %w", seriesID, err)
	}

	files, err := sonarrParseEpisodeFiles(body)
	if err != nil {
		return nil, fmt.Errorf("parse the episode files of series %d: %w", seriesID, err)
	}

	seasonDates := make(map[int]time.Time)
	for _, f := range files {
		t, err := time.Parse(time.RFC3339, f.DateAdded)
		if err != nil {
			continue // Missing or invalid date
		}
		if existing, ok := seasonDates[f.SeasonNumber]; !ok || t.After(existing) {
			seasonDates[f.SeasonNumber] = t
		}
	}
	return seasonDates, nil
}

// sonarrResolveAddedAt determines the best "added" timestamp for a season or show.
// It prefers the file-level date (from episodefile API) over the show-level added date.
func sonarrResolveAddedAt(seasonDates map[int]time.Time, seasonNumber int, showAdded string) *time.Time {
	// Prefer file-level date for the specific season
	if seasonDates != nil {
		if t, ok := seasonDates[seasonNumber]; ok {
			return &t
		}
	}
	// Fall back to show-level added date
	if showAdded != "" {
		if t, err := time.Parse(time.RFC3339, showAdded); err == nil {
			return &t
		}
	}
	return nil
}

// sonarrResolveShowAddedAt determines the best "added" timestamp for a show-level item.
// It uses the latest file date across all seasons, falling back to show.added.
func sonarrResolveShowAddedAt(seasonDates map[int]time.Time, showAdded string) *time.Time {
	if len(seasonDates) > 0 {
		var latest time.Time
		for _, t := range seasonDates {
			if t.After(latest) {
				latest = t
			}
		}
		return &latest
	}
	if showAdded != "" {
		if t, err := time.Parse(time.RFC3339, showAdded); err == nil {
			return &t
		}
	}
	return nil
}

// GetMediaItems fetches all series and seasons from Sonarr with quality and tag metadata.
// It returns a *PartialMediaError if it had to leave out some of the shows.
func (s *SonarrClient) GetMediaItems() ([]MediaItem, error) {
	// Fetch quality profiles
	profileMap, err := arrFetchQualityProfileMap(s.doRequest, "/api/v3")
	if err != nil {
		return nil, err
	}

	// Fetch tags
	tagMap, err := arrFetchTagMap(s.doRequest, "/api/v3")
	if err != nil {
		return nil, err
	}

	// Fetch all series
	body, err := s.doRequest("/api/v3/series")
	if err != nil {
		return nil, err
	}

	var seriesList []sonarrSeries
	if err := json.Unmarshal(body, &seriesList); err != nil {
		return nil, fmt.Errorf("failed to parse series: %w", err)
	}

	items := make([]MediaItem, 0, len(seriesList)*2)
	var partial *PartialMediaError

	for _, show := range seriesList {
		if show.Statistics.SizeOnDisk == 0 {
			continue
		}

		tagNames := arrResolveTagNames(show.Tags, tagMap)

		// Season AddedAt uses episodefile.dateAdded (file import time), not
		// series.added (entry creation time). Falls back to series.added when
		// a season has no file dates.
		seasonDates, err := sonarrFetchEpisodeFileDates(s.doRequest, show.ID)
		if err != nil {
			if partial == nil {
				partial = &PartialMediaError{Err: err}
			}
			partial.LeftOut = append(partial.LeftOut, show.Title)
			continue
		}

		posterURL := arrExtractPosterURL(show.Images, s.URL)

		// Emit each season as a separate scoreable item
		for _, season := range show.Seasons {
			if season.SeasonNumber == 0 || season.Statistics.SizeOnDisk == 0 {
				continue // Skip specials and empty seasons
			}

			addedAt := sonarrResolveAddedAt(seasonDates, season.SeasonNumber, show.Added)

			items = append(items, MediaItem{
				ExternalID:     fmt.Sprintf("%d-s%d", show.ID, season.SeasonNumber),
				Type:           MediaTypeSeason,
				Title:          fmt.Sprintf("%s - Season %d", show.Title, season.SeasonNumber),
				ShowTitle:      show.Title,
				ShowExternalID: strconv.Itoa(show.ID),
				Year:           show.Year,
				TMDbID:         show.TmdbID,
				SeasonNumber:   season.SeasonNumber,
				EpisodeCount:   season.Statistics.EpisodeFileCount,
				SizeBytes:      season.Statistics.SizeOnDisk,
				Path:           show.Path,
				PosterURL:      posterURL,
				SeriesStatus:   show.Status,
				QualityProfile: profileMap[show.QualityProfileID],
				Rating:         show.Ratings.Value,
				Genre:          strings.Join(show.Genres, ", "),
				Monitored:      show.Monitored && season.Monitored,
				Language:       show.OriginalLanguage.Name,
				Tags:           tagNames,
				AddedAt:        addedAt,
			})
		}

		// Also emit the show-level item for "all or nothing" strategy
		showAddedAt := sonarrResolveShowAddedAt(seasonDates, show.Added)

		items = append(items, MediaItem{
			ExternalID:     strconv.Itoa(show.ID),
			Type:           MediaTypeShow,
			Title:          show.Title,
			Year:           show.Year,
			TMDbID:         show.TmdbID,
			SizeBytes:      show.Statistics.SizeOnDisk,
			Path:           show.Path,
			PosterURL:      posterURL,
			SeriesStatus:   show.Status,
			EpisodeCount:   show.Statistics.EpisodeCount,
			QualityProfile: profileMap[show.QualityProfileID],
			Rating:         show.Ratings.Value,
			Genre:          strings.Join(show.Genres, ", "),
			Monitored:      show.Monitored,
			Language:       show.OriginalLanguage.Name,
			Tags:           tagNames,
			AddedAt:        showAddedAt,
		})
	}

	if partial != nil {
		if len(items) == 0 {
			return nil, partial.Err // Nothing is left, so this is like any other failure
		}
		return items, partial
	}
	return items, nil
}

// GetQualityProfiles, GetTags, GetLanguages are provided by arrBaseClient.

// DeleteMediaItem deletes the files of a show and then removes it from Sonarr. For a
// season it only deletes the files, because Sonarr cannot remove one.
func (s *SonarrClient) DeleteMediaItem(item MediaItem, opts DeleteOptions) error {
	d, err := s.deletion(item)
	if err != nil {
		return err
	}
	d.itemArgs = fmt.Sprintf("deleteFiles=true&addImportListExclusion=%t", opts.AddImportExclusion)
	return d.run(opts)
}

// FilesLeft implements DeletionChecker.
func (s *SonarrClient) FilesLeft(item MediaItem) (int, error) {
	d, err := s.deletion(item)
	if err != nil {
		return 0, err
	}
	return d.filesLeft()
}

func (s *SonarrClient) deletion(item MediaItem) (arrDeletion, error) {
	d := arrDeletion{arrBaseClient: &s.arrBaseClient, bulk: "/episodefile/bulk", bulkIDs: "episodeFileIds"}
	switch item.Type { //nolint:exhaustive // Sonarr only handles shows and seasons
	case MediaTypeShow:
		id, err := strconv.Atoi(item.ExternalID)
		if err != nil {
			return d, fmt.Errorf("invalid show ID %q", item.ExternalID)
		}
		d.files = fmt.Sprintf("/episodefile?seriesId=%d", id)
		d.belongs = func(f arrFile) bool { return f.SeriesID == id }
		d.item = fmt.Sprintf("/series/%d", id)
		return d, nil
	case MediaTypeSeason:
		// ExternalID for season is formatted as "seriesId-seasonNum" (e.g., "12-s1")
		seriesPart, seasonPart, ok := strings.Cut(item.ExternalID, "-s")
		id, idErr := strconv.Atoi(seriesPart)
		season, seasonErr := strconv.Atoi(seasonPart)
		if !ok || idErr != nil || seasonErr != nil {
			return d, fmt.Errorf("invalid season external ID format: %s", item.ExternalID)
		}
		// Sonarr can only list files for a whole series: it has no seasonNumber
		// filter and silently ignores one. Select the season's files here, or
		// the bulk delete would remove every season.
		d.files = fmt.Sprintf("/episodefile?seriesId=%d", id)
		d.belongs = func(f arrFile) bool { return f.SeriesID == id && f.SeasonNumber == season }
		return d, nil
	default:
		return d, fmt.Errorf("unsupported media type for sonarr deletion: %s", item.Type)
	}
}
