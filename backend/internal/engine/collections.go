package engine

import (
	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
)

// MatchCollections finds the items of collections in the library. An item of a media
// server can be in several apps, and all of them count. If the library does not have an
// item, its collection gets a key that matches nothing, so that Rank keeps it.
func MatchCollections(collections []integrations.Collection, library []integrations.MediaItem) []Collection {
	byTMDb := make(map[integrations.TMDbKey][]string)
	for _, item := range library {
		if item.Type == integrations.MediaTypeSeason {
			continue // Collections have shows
		}
		if tmdb := item.TMDbKey(); !tmdb.IsZero() {
			byTMDb[tmdb] = append(byTMDb[tmdb], itemKey(item))
		}
	}

	matched := make([]Collection, 0, len(collections))
	for _, c := range collections {
		items := make(map[string]bool, len(c.Items))
		for _, item := range c.Items {
			keys := byTMDb[item.TMDb]
			if len(keys) == 0 { // From an app itself, or not in the library
				keys = []string{db.ItemKey(c.IntegrationID, item.ID)}
			}
			for _, key := range keys {
				items[key] = true
			}
		}
		matched = append(matched, Collection{IntegrationID: c.IntegrationID, ID: c.ID, Name: c.Name, Items: items})
	}
	return matched
}
