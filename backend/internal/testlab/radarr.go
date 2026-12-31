package testlab

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// Movie describes a movie with one file in a fake Radarr.
type Movie struct {
	Title      string
	Year       int
	Size       int64
	Rating     float64
	Added      time.Time
	Collection string // Empty if the movie is in none
	RootFolder string // The default is the first one
}

// Radarr is a fake Radarr.
type Radarr struct {
	*arr
	movies []radarrMovie
}

type radarrMovie struct {
	ID               int               `json:"id"`
	Title            string            `json:"title"`
	Year             int               `json:"year"`
	TmdbID           int               `json:"tmdbId"`
	Path             string            `json:"path"`
	Monitored        bool              `json:"monitored"`
	HasFile          bool              `json:"hasFile"`
	SizeOnDisk       int64             `json:"sizeOnDisk"`
	OriginalLanguage language          `json:"originalLanguage"`
	Ratings          map[string]rating `json:"ratings"`
	Genres           []string          `json:"genres"`
	Tags             []int             `json:"tags"`
	QualityProfileID int               `json:"qualityProfileId"`
	Added            string            `json:"added"`
	MovieFile        *radarrMovieFile  `json:"movieFile,omitempty"`
	Images           []any             `json:"images"`
	Collection       *radarrCollection `json:"collection,omitempty"`
}

type radarrMovieFile struct {
	ID        int    `json:"id"`
	MovieID   int    `json:"movieId"`
	Size      int64  `json:"size"`
	DateAdded string `json:"dateAdded"`
}

type radarrCollection struct {
	Title  string `json:"title"`
	Name   string `json:"name"`
	TmdbID int    `json:"tmdbId"`
}

// NewRadarr creates a fake Radarr and stores the movies on its disks. Movies get
// IDs from 1 in the given order.
func NewRadarr(storage Storage, movies ...Movie) *Radarr {
	r := &Radarr{arr: newArr("radarr", "/api/v3", "6.0.0.0", storage)}
	r.handle("GET", "/movie", r.list)
	r.handle("GET", "/movie/{id}", r.get)
	r.handle("DELETE", "/movie/{id}", r.delete)
	r.handle("GET", "/moviefile", r.listFiles)
	r.handle("DELETE", "/moviefile/bulk", r.deleteFiles)

	collections := map[string]*radarrCollection{"": nil}
	for i, m := range movies {
		if _, ok := collections[m.Collection]; !ok {
			collections[m.Collection] = &radarrCollection{Title: m.Collection, Name: m.Collection, TmdbID: 9000 + len(collections)}
		}
		id, added := i+1, timestamp(m.Added)
		movie := radarrMovie{
			ID: id, Title: m.Title, Year: m.Year, TmdbID: 1000 + id,
			Path:             r.itemPath(m.RootFolder, m.Title, m.Year),
			Monitored:        true,
			HasFile:          true,
			SizeOnDisk:       m.Size,
			OriginalLanguage: english,
			Ratings:          map[string]rating{"imdb": {Votes: 1000, Value: m.Rating}},
			Genres:           []string{"Science Fiction"},
			Tags:             []int{},
			QualityProfileID: qualityProfileID,
			Added:            added,
			MovieFile:        &radarrMovieFile{ID: id, MovieID: id, Size: m.Size, DateAdded: added},
			Images:           []any{},
			Collection:       collections[m.Collection],
		}
		r.disk(movie.Path).store(m.Size)
		r.movies = append(r.movies, movie)
	}
	return r
}

func (r *Radarr) list(*http.Request) (any, error) { return slices.Clone(r.movies), nil }

func (r *Radarr) get(req *http.Request) (any, error) {
	id, err := pathID(req)
	if err != nil {
		return nil, err
	}
	i, err := r.find(id)
	if err != nil {
		return nil, err
	}
	return r.movies[i], nil
}

// find returns the index of a movie.
func (r *Radarr) find(id int) (int, error) {
	i := slices.IndexFunc(r.movies, func(m radarrMovie) bool { return m.ID == id })
	if i < 0 {
		return 0, apiError{http.StatusNotFound, fmt.Sprintf("Movie with ID %d does not exist", id)}
	}
	return i, nil
}

// listFiles lists the files of a movie. As in Radarr, the list is also empty if the
// movie does not exist.
func (r *Radarr) listFiles(req *http.Request) (any, error) {
	query := req.URL.Query()
	if query.Has("movieFileIds") {
		return nil, apiError{http.StatusNotImplemented, "testlab: movieFileIds is not implemented"}
	}
	if !query.Has("movieId") {
		return nil, apiError{http.StatusBadRequest, "movieId or movieFileIds must be provided"}
	}
	id, err := strconv.Atoi(query.Get("movieId"))
	if err != nil {
		return nil, apiError{http.StatusBadRequest, "The value is not valid for movieId."}
	}
	files := []radarrMovieFile{}
	if i, err := r.find(id); err == nil && r.movies[i].MovieFile != nil {
		files = append(files, *r.movies[i].MovieFile)
	}
	return files, nil
}

// deleteFiles deletes the given files and keeps the movies. It answers when they are
// gone. A file that cannot be deleted stays listed.
func (r *Radarr) deleteFiles(req *http.Request) (any, error) {
	ids, err := fileIDs(req, "movieFileIds")
	if err != nil {
		return nil, err
	}
	withFile := func(id int) *radarrMovie {
		for i := range r.movies {
			if f := r.movies[i].MovieFile; f != nil && f.ID == id {
				return &r.movies[i]
			}
		}
		return nil
	}
	for _, id := range ids {
		if withFile(id) == nil {
			return nil, fmt.Errorf("Expected query to return %d rows but returned fewer", len(ids)) //nolint:staticcheck,revive // Radarr's message
		}
	}
	for _, id := range ids {
		movie := withFile(id)
		if movie == nil {
			continue // Deleted by another request in the meantime
		}
		if err := r.waitForDisk(movie.Path); err != nil {
			return nil, apiError{http.StatusInternalServerError, "Unable to delete movie file"}
		}
		if movie = withFile(id); movie != nil {
			if err := r.discard(movie.Path, movie.SizeOnDisk); err != nil {
				return nil, apiError{http.StatusInternalServerError, "Unable to delete movie file"}
			}
			movie.MovieFile, movie.HasFile, movie.SizeOnDisk = nil, false, 0
		}
	}
	return struct{}{}, nil
}

// delete removes the movie, and its file only if asked.
func (r *Radarr) delete(req *http.Request) (any, error) {
	id, err := pathID(req)
	if err != nil {
		return nil, err
	}
	deleteFiles, err := queryBool(req, "deleteFiles")
	if err != nil {
		return nil, err
	}
	if _, err := queryBool(req, "addImportExclusion"); err != nil {
		return nil, err
	}
	i, err := r.find(id)
	if err != nil {
		return nil, err
	}
	if deleteFiles && r.movies[i].HasFile {
		r.deleteFolder(r.movies[i].Path, []int64{r.movies[i].SizeOnDisk})
	}
	r.movies = slices.Delete(r.movies, i, i+1)
	return nil, nil
}
