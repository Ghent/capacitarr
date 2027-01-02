package integrations

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"slices"
)

// Collection is a collection as its server knows it. Only the server and the ID identify
// it: users can rename it, and several can have the same name.
type Collection struct {
	IntegrationID uint // Set by LoadCollections
	ID            string
	Name          string
	Items         []CollectionItem
}

// CollectionItem is an item that a collection has, with files.
type CollectionItem struct {
	ID string // On the server of the collection
	// TMDb is how to find the item of a media server in the *arr apps. It is zero if the
	// server does not know it, or if the collection is from an *arr app itself.
	TMDb TMDbKey
}

// CollectionProvider is implemented by integrations that have collections: Radarr, Plex,
// Jellyfin, and Emby. It returns an error if it cannot load all of their items, because a
// collection could otherwise be deleted without noticing that an item has to stay.
type CollectionProvider interface {
	GetCollections() ([]Collection, error)
}

// Verify the clients satisfy CollectionProvider at compile time.
var (
	_ CollectionProvider = (*RadarrClient)(nil)
	_ CollectionProvider = (*PlexClient)(nil)
	_ CollectionProvider = (*JellyfinClient)(nil)
	_ CollectionProvider = (*EmbyClient)(nil)
)

// LoadCollections returns the collections of every server, and the servers that could not
// provide them.
func (r *IntegrationRegistry) LoadCollections() ([]Collection, []MissingData) {
	r.mu.RLock()
	providers := maps.Clone(r.collectionProviders)
	r.mu.RUnlock()

	var all []Collection
	var missing []MissingData
	for _, id := range slices.Sorted(maps.Keys(providers)) {
		collections, err := providers[id].GetCollections()
		if err != nil {
			slog.Error("Failed to load collections", "component", "integrations", "integrationID", id, "error", err)
			missing = append(missing, MissingData{IntegrationID: id, Kind: EnrichCapCollections})
			continue
		}
		for _, c := range collections {
			c.IntegrationID = id
			all = append(all, c)
		}
	}
	return all, missing
}

// GetCollections implements CollectionProvider with the TMDb collections of the movies.
// Movies without a file do not count, because there is nothing to delete.
func (r *RadarrClient) GetCollections() ([]Collection, error) {
	movies, err := r.getCachedMovies()
	if err != nil {
		return nil, fmt.Errorf("fetch movies: %w", err)
	}
	var collections []Collection
	index := make(map[int]int) // By TMDb ID
	for _, m := range movies {
		if !m.HasFile || m.Collection == nil || m.Collection.TmdbID == 0 {
			continue
		}
		i, known := index[m.Collection.TmdbID]
		if !known {
			i = len(collections)
			index[m.Collection.TmdbID] = i
			collections = append(collections, Collection{ID: fmt.Sprint(m.Collection.TmdbID), Name: m.Collection.Title})
		}
		collections[i].Items = append(collections[i].Items, CollectionItem{ID: fmt.Sprint(m.ID)})
	}
	return collections, nil
}

// plexCollectionResponse maps /library/sections/{id}/collections response
type plexCollectionResponse struct {
	MediaContainer struct {
		Metadata []struct {
			RatingKey  string `json:"ratingKey"`
			Title      string `json:"title"`
			ChildCount int    `json:"childCount"`
			Smart      string `json:"smart"` // "1", or left out
		} `json:"Metadata"`
	} `json:"MediaContainer"`
}

// GetCollections implements CollectionProvider. It asks for the items of each collection,
// because an item only names two of its collections, and can name them by an old name.
// Smart collections are left out: they are saved filters, which can match anything.
func (p *PlexClient) GetCollections() ([]Collection, error) {
	libraries, err := p.videoLibraries()
	if err != nil {
		return nil, err
	}
	var collections []Collection
	for _, library := range libraries {
		var list plexCollectionResponse
		if err := p.getJSON("/library/sections/"+url.PathEscape(library.Key)+"/collections", &list); err != nil {
			return nil, fmt.Errorf("fetch collections of library %q: %w", library.Title, err)
		}
		for _, c := range list.MediaContainer.Metadata {
			if c.Smart == "1" || c.ChildCount == 0 {
				continue
			}
			var children plexMediaResponse
			if err := p.getJSON("/library/collections/"+url.PathEscape(c.RatingKey)+"/children?includeGuids=1", &children); err != nil {
				return nil, fmt.Errorf("fetch collection %q: %w", c.Title, err)
			}
			items := children.MediaContainer.Metadata
			if len(items) < c.ChildCount {
				return nil, fmt.Errorf("collection %q has %d items, but Plex only sent %d", c.Title, c.ChildCount, len(items))
			}
			collection := Collection{ID: c.RatingKey, Name: c.Title}
			for _, item := range items {
				collection.Items = append(collection.Items, CollectionItem{ID: item.RatingKey, TMDb: plexTMDbKey(item)})
			}
			collections = append(collections, collection)
		}
	}
	return collections, nil
}

func (p *PlexClient) getJSON(endpoint string, into any) error {
	body, err := p.doRequest(endpoint)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, into)
}

// GetCollections implements CollectionProvider with the box sets.
func (j *JellyfinClient) GetCollections() ([]Collection, error) {
	user, err := j.GetAdminUserID()
	if err != nil {
		return nil, fmt.Errorf("find a Jellyfin administrator: %w", err)
	}
	return boxSets(j.doRequest, user)
}

// GetCollections implements CollectionProvider with the box sets.
func (e *EmbyClient) GetCollections() ([]Collection, error) {
	user, err := e.GetAdminUserID()
	if err != nil {
		return nil, fmt.Errorf("find an Emby administrator: %w", err)
	}
	return boxSets(e.doRequest, user)
}

// boxSets loads the box sets of a Jellyfin or Emby server, which answer alike.
func boxSets(get func(endpoint string) ([]byte, error), user string) ([]Collection, error) {
	type item struct {
		ID          string            `json:"Id"`
		Name        string            `json:"Name"`
		Type        string            `json:"Type"`
		ProviderIDs map[string]string `json:"ProviderIds"`
	}
	list := func(query string) ([]item, error) {
		body, err := get("/Users/" + url.PathEscape(user) + "/Items?" + query + "&Fields=ProviderIds")
		if err != nil {
			return nil, err
		}
		var answer struct {
			Items            []item `json:"Items"`
			TotalRecordCount int    `json:"TotalRecordCount"`
		}
		if err := json.Unmarshal(body, &answer); err != nil {
			return nil, err
		}
		if len(answer.Items) < answer.TotalRecordCount {
			return nil, fmt.Errorf("the server has %d, but only sent %d", answer.TotalRecordCount, len(answer.Items))
		}
		return answer.Items, nil
	}

	sets, err := list("IncludeItemTypes=BoxSet&Recursive=true")
	if err != nil {
		return nil, fmt.Errorf("fetch box sets: %w", err)
	}
	collections := make([]Collection, 0, len(sets))
	for _, set := range sets {
		children, err := list("ParentId=" + url.QueryEscape(set.ID))
		if err != nil {
			return nil, fmt.Errorf("fetch box set %q: %w", set.Name, err)
		}
		collection := Collection{ID: set.ID, Name: set.Name}
		for _, child := range children {
			collection.Items = append(collection.Items, CollectionItem{ID: child.ID, TMDb: mediaServerTMDbKey(child.Type, child.ProviderIDs)})
		}
		collections = append(collections, collection)
	}
	return collections, nil
}

// collectionNames returns the names of the collections of each item, for rules.
func collectionNames(collections []Collection) map[TMDbKey][]string {
	names := make(map[TMDbKey][]string)
	for _, c := range collections {
		for _, item := range c.Items {
			if !item.TMDb.IsZero() {
				names[item.TMDb] = append(names[item.TMDb], c.Name)
			}
		}
	}
	return names
}
