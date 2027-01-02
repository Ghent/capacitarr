package apishape

import (
	"encoding/json"
	"strconv"
)

// app describes how to record an app.
type app struct {
	keyHeader string
	version   source
	requests  []request
}

// request is a GET request that one of our clients sends. Its path can have a
// placeholder, which is filled with IDs from another answer.
type request struct {
	path string
	ids  source
}

// source is a request, and what to use from its answer. For IDs, it must be an earlier
// request of the same app.
type source struct {
	path string
	pick func(answer []byte) ([]string, error)
}

// apps lists the requests to compare. Add every new GET request of a client here.
var apps = map[string]app{
	"radarr": {
		keyHeader: "X-Api-Key",
		version:   source{"/api/v3/system/status", arrVersion},
		requests: append(arrRequests("/api/v3"),
			request{path: "/api/v3/movie"},
			request{"/api/v3/movie/{id}", source{"/api/v3/movie", arrIDs}},
			request{"/api/v3/moviefile?movieId={id}", source{"/api/v3/movie", arrIDs}},
		),
	},
	"sonarr": {
		keyHeader: "X-Api-Key",
		version:   source{"/api/v3/system/status", arrVersion},
		requests: append(arrRequests("/api/v3"),
			request{path: "/api/v3/series"},
			request{"/api/v3/series/{id}", source{"/api/v3/series", arrIDs}},
			request{"/api/v3/episodefile?seriesId={id}", source{"/api/v3/series", arrIDs}},
		),
	},
	"plex": {
		keyHeader: "X-Plex-Token",
		version:   source{"/identity", plexVersion},
		requests: []request{
			{path: "/library/sections"},
			{"/library/sections/{movies}/all?includeGuids=1", source{"/library/sections", plexLibraries("movie")}},
			{"/library/sections/{shows}/all?includeGuids=1", source{"/library/sections", plexLibraries("show")}},
			{"/library/metadata/{movie}", source{"/library/sections/{movies}/all?includeGuids=1", plexItems}},
			{"/library/metadata/{show}", source{"/library/sections/{shows}/all?includeGuids=1", plexItems}},
			{"/library/sections/{movies}/label", source{"/library/sections", plexLibraries("movie")}},
			{"/library/sections/{shows}/label", source{"/library/sections", plexLibraries("show")}},
			{"/library/sections/{movies}/collections", source{"/library/sections", plexLibraries("movie")}},
			{"/library/sections/{shows}/collections", source{"/library/sections", plexLibraries("show")}},
			{"/library/collections/{movies}/children?includeGuids=1", source{"/library/sections/{movies}/collections", plexItems}},
			{"/library/collections/{shows}/children?includeGuids=1", source{"/library/sections/{shows}/collections", plexItems}},
			{path: "/library/onDeck?includeGuids=1"},
			{path: "/hubs/search?query=the&includeGuids=1&limit=25"},
			{path: "/accounts"},
			// The newest plays, because Plex sends fewer fields for media that is gone.
			{path: "/status/sessions/history/all?X-Plex-Container-Start=0&X-Plex-Container-Size=1000&sort=viewedAt:desc"},
		},
	},
}

// arrRequests returns the requests that the *arr apps have in common.
func arrRequests(prefix string) []request {
	return []request{
		{path: prefix + "/system/status"},
		{path: prefix + "/diskspace"},
		{path: prefix + "/rootfolder"},
		{path: prefix + "/qualityprofile"},
		{path: prefix + "/language"},
		{path: prefix + "/tag"},
		{path: prefix + "/config/mediamanagement"},
	}
}

func arrVersion(answer []byte) ([]string, error) {
	var status struct {
		Version string `json:"version"`
	}
	err := json.Unmarshal(answer, &status)
	return []string{status.Version}, err
}

func arrIDs(answer []byte) ([]string, error) {
	var items []struct {
		ID int `json:"id"`
	}
	err := json.Unmarshal(answer, &items)
	ids := make([]string, len(items))
	for i, item := range items {
		ids[i] = strconv.Itoa(item.ID)
	}
	return ids, err
}

func plexVersion(answer []byte) ([]string, error) {
	var identity struct {
		MediaContainer struct {
			Version string `json:"version"`
		} `json:"MediaContainer"`
	}
	err := json.Unmarshal(answer, &identity)
	return []string{identity.MediaContainer.Version}, err
}

func plexItems(answer []byte) ([]string, error) {
	var items struct {
		MediaContainer struct {
			Metadata []struct {
				RatingKey string `json:"ratingKey"`
			} `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	err := json.Unmarshal(answer, &items)
	keys := make([]string, len(items.MediaContainer.Metadata))
	for i, item := range items.MediaContainer.Metadata {
		keys[i] = item.RatingKey
	}
	return keys, err
}

// plexLibraries picks the libraries of one type.
func plexLibraries(kind string) func([]byte) ([]string, error) {
	return func(answer []byte) ([]string, error) {
		var libraries struct {
			MediaContainer struct {
				Directory []struct {
					Key  string `json:"key"`
					Type string `json:"type"`
				} `json:"Directory"`
			} `json:"MediaContainer"`
		}
		err := json.Unmarshal(answer, &libraries)
		var keys []string
		for _, library := range libraries.MediaContainer.Directory {
			if library.Type == kind {
				keys = append(keys, library.Key)
			}
		}
		return keys, err
	}
}
