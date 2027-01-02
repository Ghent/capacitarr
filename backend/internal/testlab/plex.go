package testlab

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PlexLibrary describes a library of a fake Plex.
type PlexLibrary struct {
	Title string
	Type  string // "movie" or "show"
	Items []PlexItem
	// SmartCollections are saved filters. In the lab, they match every item.
	SmartCollections []string
}

// PlexItem describes a movie or show in a fake Plex. It stays when Radarr or Sonarr
// deletes its files, because Plex only notices that when it scans its folders.
type PlexItem struct {
	Title string
	Year  int
	// TmdbID links the item to Radarr and Sonarr. In the lab, their first items have
	// the IDs 1001 and 3001.
	TmdbID      int
	Added       time.Time
	Collections []string
	Labels      []string
	Plays       []PlexPlay
}

// PlexPlay is a play of a movie, or of an episode of a show.
type PlexPlay struct {
	User            string
	At              time.Time
	Season, Episode int // Only for shows
}

// PlexState is what users see of an item in Plex.
type PlexState struct {
	RatingKey string
	Labels    []string
	// Poster is the selected picture. It is nil if there is none.
	Poster []byte
	// PosterLocked keeps Plex from changing the poster when it refreshes the item.
	PosterLocked bool
}

// Plex is a fake Plex Media Server. Plex is closed source, so the fake does what a real
// server, version 1.43.6, did with dummy files.
type Plex struct {
	mux       *http.ServeMux
	mu        sync.Mutex // Held while an endpoint runs
	libraries []PlexLibrary
	items     []*plexItem
	users     []string // The ID of an account is its position, from 1
	// labels are all that were ever used. Plex lists them for every library, even when
	// no item has them any more. The key of a label is its position, from 1.
	labels      []string
	collections []*plexCollection
}

type plexCollection struct {
	key     string // Plex calls it ratingKey, like those of items
	library int
	title   string // RenameCollection changes only this one. The items keep the old name.
	smart   bool
	items   []*plexItem
}

type plexItem struct {
	PlexItem            // Its labels are only those at the start
	key          string // Plex calls it ratingKey
	library      int    // Key of its library
	kind         string // "movie" or "show"
	labels       []string
	poster       []byte
	posterLocked bool
	original     []byte // The poster that Plex found itself
}

// NewPlex creates a fake Plex. Libraries and items get keys from 1 in the given order.
func NewPlex(libraries ...PlexLibrary) *Plex {
	p := &Plex{mux: http.NewServeMux(), libraries: libraries}
	p.mux.HandleFunc("/", unsupported)
	for pattern, fn := range map[string]endpoint{
		"GET /identity":                    p.identity,
		"GET /accounts":                    p.listAccounts,
		"GET /library/sections":            p.listLibraries,
		"GET /library/sections/{id}/all":   p.listItems,
		"PUT /library/sections/{id}/all":   p.editLibrary,
		"GET /library/sections/{id}/label": p.listLabels,

		"GET /library/sections/{id}/collections": p.listCollections,
		"GET /library/collections/{id}/children": p.listCollectionItems,

		"GET /library/metadata/{id}":          p.getItem,
		"PUT /library/metadata/{id}":          p.editItem,
		"PUT /library/metadata/{id}/thumb":    p.selectPoster,
		"POST /library/metadata/{id}/posters": p.uploadPoster,
		"GET /library/onDeck":                 p.listOnDeck,
		"GET /hubs/search":                    p.search,
		"GET /status/sessions/history/all":    p.listHistory,
	} {
		p.mux.HandleFunc(pattern, answer(&p.mu, fn))
	}
	p.mux.HandleFunc("GET /library/metadata/{id}/thumb", p.servePoster)

	for i, library := range libraries {
		if library.Type != "movie" && library.Type != "show" {
			panic(fmt.Sprintf("testlab: Plex has no library type %q", library.Type))
		}
		for _, item := range library.Items {
			poster := []byte("The poster of " + item.Title)
			added := &plexItem{
				PlexItem: item, key: strconv.Itoa(len(p.items) + 1), library: i + 1, kind: library.Type,
				poster: poster, original: poster,
			}
			for _, label := range item.Labels {
				added.labels = append(added.labels, p.label(label))
			}
			for _, play := range item.Plays {
				if !slices.Contains(p.users, play.User) {
					p.users = append(p.users, play.User)
				}
			}
			p.items = append(p.items, added)
		}
	}
	p.addCollections()
	return p
}

// addCollections creates the collections that the items name, and the smart ones.
func (p *Plex) addCollections() {
	add := func(library int, title string) *plexCollection {
		c := &plexCollection{key: strconv.Itoa(len(p.items) + len(p.collections) + 1), library: library, title: title}
		p.collections = append(p.collections, c)
		return c
	}
	for _, item := range p.items {
		for _, title := range item.Collections {
			i := slices.IndexFunc(p.collections, func(c *plexCollection) bool { return c.library == item.library && c.title == title })
			if i < 0 {
				add(item.library, title)
				i = len(p.collections) - 1
			}
			p.collections[i].items = append(p.collections[i].items, item)
		}
	}
	for i, library := range p.libraries {
		for _, title := range library.SmartCollections {
			c := add(i+1, title)
			c.smart = true
			c.items = slices.DeleteFunc(slices.Clone(p.items), func(item *plexItem) bool { return item.library != i+1 })
		}
	}
}

// Type implements Service.
func (p *Plex) Type() string { return "plex" }

// ServeHTTP implements Service. Like Plex, it accepts the token in the query string or
// in a header, and only tells its version without one.
func (p *Plex) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token := cmp.Or(r.URL.Query().Get("X-Plex-Token"), r.Header.Get("X-Plex-Token"))
	if token != APIKey && r.URL.Path != "/identity" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	p.mux.ServeHTTP(w, r)
}

// State returns the state of the first item with the title and year.
func (p *Plex) State(title string, year int) PlexState {
	p.mu.Lock()
	defer p.mu.Unlock()
	item := p.named(title, year)
	return PlexState{
		RatingKey: item.key, Labels: slices.Clone(item.labels), Poster: item.poster, PosterLocked: item.posterLocked,
	}
}

// Label adds a label to the first item with the title and year, like a user does in Plex.
func (p *Plex) Label(title string, year int, label string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.addLabels(p.named(title, year), []string{label})
}

// RenameCollection gives the collections with a name another one. As in Plex, the lists of
// items keep the old name.
func (p *Plex) RenameCollection(from, to string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.collections {
		if c.title == from {
			c.title = to
		}
	}
}

func (p *Plex) named(title string, year int) *plexItem {
	for _, item := range p.items {
		if item.Title == title && item.Year == year {
			return item
		}
	}
	panic(fmt.Sprintf("testlab: Plex has no item %s (%d)", title, year))
}

// label returns the label as Plex knows it. The first use decides the upper and lower
// case, and adds it to the list.
func (p *Plex) label(name string) string {
	for _, known := range p.labels {
		if strings.EqualFold(known, name) {
			return known
		}
	}
	p.labels = append(p.labels, name)
	return name
}

type object map[string]any

// plexList is an answer with a list, which Plex leaves out if it is empty.
func plexList[T any](name string, list []T) any {
	container := object{"size": len(list)}
	if len(list) > 0 {
		container[name] = list
	}
	return object{"MediaContainer": container}
}

func (p *Plex) identity(*http.Request) (any, error) {
	return object{"MediaContainer": object{"size": 0, "version": "1.43.6.0"}}, nil
}

func (p *Plex) listAccounts(*http.Request) (any, error) {
	accounts := make([]object, len(p.users))
	for i, name := range p.users {
		accounts[i] = object{"id": i + 1, "key": fmt.Sprintf("/accounts/%d", i+1), "name": name}
	}
	return plexList("Account", accounts), nil
}

func (p *Plex) listLibraries(*http.Request) (any, error) {
	libraries := make([]object, len(p.libraries))
	for i, library := range p.libraries {
		libraries[i] = object{"key": strconv.Itoa(i + 1), "title": library.Title, "type": library.Type}
	}
	return plexList("Directory", libraries), nil
}

// library reads the key of a library from the path.
func (p *Plex) library(r *http.Request) (int, error) {
	id, err := pathID(r)
	if err != nil || id < 1 || id > len(p.libraries) {
		return 0, apiError{http.StatusNotFound, "Not Found"}
	}
	return id, nil
}

// item finds the item of the path.
func (p *Plex) item(r *http.Request) (*plexItem, error) {
	for _, item := range p.items {
		if item.key == r.PathValue("id") {
			return item, nil
		}
	}
	return nil, apiError{http.StatusNotFound, "Not Found"}
}

// listItems lists the movies or shows of a library, or only those with a label.
func (p *Plex) listItems(r *http.Request) (any, error) {
	library, err := p.library(r)
	if err != nil {
		return nil, err
	}
	query := r.URL.Query()
	hasLabel := func(item *plexItem) bool {
		return slices.ContainsFunc(item.labels, func(name string) bool {
			return strconv.Itoa(slices.Index(p.labels, name)+1) == query.Get("label")
		})
	}
	var found []object
	for _, item := range p.items {
		if item.library == library && (!query.Has("label") || hasLabel(item)) {
			found = append(found, item.metadata(query.Get("includeGuids") == "1"))
		}
	}
	return plexList("Metadata", found), nil
}

// metadata is how a list shows an item. It has no labels, and only the first two
// collections, even if there are more.
func (i *plexItem) metadata(withGUIDs bool) object {
	m := object{
		"ratingKey": i.key, "key": "/library/metadata/" + i.key, "guid": "plex://" + i.kind + "/" + i.key,
		"type": i.kind, "title": i.Title, "year": i.Year,
	}
	if !i.Added.IsZero() {
		m["addedAt"] = i.Added.Unix()
	}
	if withGUIDs {
		m["Guid"] = []object{{"id": fmt.Sprintf("tmdb://%d", i.TmdbID)}}
	}
	collections := make([]object, 0, 2)
	for _, name := range i.Collections[:min(2, len(i.Collections))] {
		collections = append(collections, object{"tag": name})
	}
	if len(collections) > 0 {
		m["Collection"] = collections
	}
	return m
}

// getItem shows one item. It leaves out the labels and collections, because no client reads
// them here and the recording of Plex has none.
func (p *Plex) getItem(r *http.Request) (any, error) {
	item, err := p.item(r)
	if err != nil {
		return nil, err
	}
	m := item.metadata(true)
	m["librarySectionID"] = item.library
	delete(m, "Collection")
	return plexList("Metadata", []object{m}), nil
}

func (p *Plex) listCollections(r *http.Request) (any, error) {
	library, err := p.library(r)
	if err != nil {
		return nil, err
	}
	var found []object
	for _, c := range p.collections {
		if c.library != library {
			continue
		}
		collection := object{
			"ratingKey": c.key, "key": "/library/collections/" + c.key + "/children", "guid": "collection://" + c.key,
			"type": "collection", "title": c.title, "subtype": p.libraries[library-1].Type, "childCount": len(c.items),
		}
		if c.smart {
			collection["smart"] = "1"
		}
		found = append(found, collection)
	}
	return plexList("Metadata", found), nil
}

func (p *Plex) listCollectionItems(r *http.Request) (any, error) {
	i := slices.IndexFunc(p.collections, func(c *plexCollection) bool { return c.key == r.PathValue("id") })
	if i < 0 {
		return nil, apiError{http.StatusNotFound, "Not Found"}
	}
	found := make([]object, 0, len(p.collections[i].items))
	for _, item := range p.collections[i].items {
		found = append(found, item.metadata(r.URL.Query().Get("includeGuids") == "1"))
	}
	return plexList("Metadata", found), nil
}

func (p *Plex) listLabels(r *http.Request) (any, error) {
	if _, err := p.library(r); err != nil {
		return nil, err
	}
	labels := make([]object, len(p.labels))
	for i, name := range p.labels {
		labels[i] = object{"key": strconv.Itoa(i + 1), "title": name}
	}
	return plexList("Directory", labels), nil
}

// plexEdit is what the query of an edit asks for.
type plexEdit struct {
	editsLabels  bool
	add, remove  []string
	clearsPoster bool
	posterLock   string // "0", "1", or empty if the lock stays as it is
	hasField     bool   // Whether it names any field that Plex has
}

var plexAddsLabel = regexp.MustCompile(`^label\[\d+]\.tag\.tag$`)

func parsePlexEdit(r *http.Request) (plexEdit, error) {
	var e plexEdit
	query := r.URL.Query()
	for _, name := range slices.Sorted(maps.Keys(query)) {
		value := query.Get(name)
		switch {
		case name == "X-Plex-Token", name == "type", name == "id":
		case name == "poster.locked": // Plex has no such field. It is called thumb.
		case name == "label.locked":
			e.hasField = true
		case plexAddsLabel.MatchString(name):
			e.hasField, e.editsLabels = true, true
			e.add = append(e.add, value)
		case name == "label[].tag.tag-":
			e.hasField, e.editsLabels = true, true
			for _, part := range strings.Split(value, ",") { // Plex decodes each part once more
				if decoded, err := url.PathUnescape(part); err == nil {
					part = decoded
				}
				e.remove = append(e.remove, part)
			}
		case name == "thumb" && value == "":
			e.hasField, e.clearsPoster = true, true
		case name == "thumb.locked":
			e.hasField, e.posterLock = true, value
		default:
			return e, apiError{http.StatusNotImplemented, "testlab: editing " + name + " is not implemented"}
		}
	}
	return e, nil
}

// editItem changes an item. The labels that the request adds replace all others. A
// request to remove one label adds none, so it removes them all.
func (p *Plex) editItem(r *http.Request) (any, error) {
	item, err := p.item(r)
	if err != nil {
		return nil, err
	}
	edit, err := parsePlexEdit(r)
	if err != nil {
		return nil, err
	}
	if !edit.hasField {
		return nil, apiError{http.StatusBadRequest, "Bad Request"}
	}
	if edit.editsLabels {
		item.labels = nil
		p.addLabels(item, edit.add)
	}
	if edit.clearsPoster { // The lock stays as it is, so a refresh may not find a new one
		item.poster = nil
	}
	if edit.posterLock != "" {
		item.posterLocked = edit.posterLock == "1"
	}
	return nil, nil
}

// editLibrary adds or removes labels of the items with the given IDs, and keeps their
// other labels. Without IDs, it changes the whole library. Items that do not exist are
// not an error.
func (p *Plex) editLibrary(r *http.Request) (any, error) {
	library, err := p.library(r)
	if err != nil {
		return nil, err
	}
	edit, err := parsePlexEdit(r)
	if err != nil {
		return nil, err
	}
	if edit.clearsPoster || edit.posterLock != "" {
		return nil, apiError{http.StatusNotImplemented, "testlab: editing posters of a library is not implemented"}
	}
	query := r.URL.Query()
	kind, ok := map[string]string{"1": "movie", "2": "show"}[query.Get("type")]
	if !ok {
		return nil, apiError{http.StatusBadRequest, "Bad Request"}
	}
	ids := strings.Split(query.Get("id"), ",")
	for _, item := range p.items {
		if item.library != library || item.kind != kind || query.Has("id") && !slices.Contains(ids, item.key) {
			continue
		}
		p.addLabels(item, edit.add)
		item.labels = slices.DeleteFunc(item.labels, func(label string) bool {
			return slices.ContainsFunc(edit.remove, func(name string) bool { return strings.EqualFold(name, label) })
		})
	}
	return nil, nil
}

func (p *Plex) addLabels(item *plexItem, names []string) {
	for _, name := range names {
		if label := p.label(name); !slices.Contains(item.labels, label) {
			item.labels = append(item.labels, label)
		}
	}
}

// uploadPoster selects the uploaded picture and locks it. Plex accepts a form or the
// plain picture, and does not check whether it is one.
func (p *Plex) uploadPoster(r *http.Request) (any, error) {
	item, err := p.item(r)
	if err != nil {
		return nil, err
	}
	if r.URL.Query().Has("url") {
		return nil, apiError{http.StatusNotImplemented, "testlab: posters from a URL are not implemented"}
	}
	picture := io.Reader(r.Body)
	if form, err := r.MultipartReader(); err == nil {
		if picture, err = form.NextPart(); err != nil {
			return nil, apiError{http.StatusNotAcceptable, "Not Acceptable"}
		}
	} else if !errors.Is(err, http.ErrNotMultipart) {
		return nil, apiError{http.StatusBadRequest, err.Error()}
	}
	data, err := io.ReadAll(picture)
	if err != nil {
		return nil, apiError{http.StatusBadRequest, err.Error()}
	}
	if len(data) == 0 {
		return nil, apiError{http.StatusNotAcceptable, "Not Acceptable"}
	}
	item.poster, item.posterLocked = data, true
	return nil, nil
}

// selectPoster goes back to the poster that Plex found itself, and locks it.
func (p *Plex) selectPoster(r *http.Request) (any, error) {
	item, err := p.item(r)
	if err != nil {
		return nil, err
	}
	if r.URL.Query().Get("url") != "default://" {
		return nil, apiError{http.StatusNotImplemented, "testlab: selecting another poster is not implemented"}
	}
	item.poster, item.posterLocked = item.original, true
	return nil, nil
}

func (p *Plex) servePoster(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	item, err := p.item(r)
	var poster []byte
	if err == nil {
		poster = item.poster
	}
	p.mu.Unlock()
	if poster == nil {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(poster))
}

// listOnDeck is always empty, because nobody stops in the middle of anything.
func (p *Plex) listOnDeck(*http.Request) (any, error) {
	return plexList[object]("Metadata", nil), nil
}

// search finds the items whose title has every word of the query.
func (p *Plex) search(r *http.Request) (any, error) {
	query := r.URL.Query()
	limit, err := strconv.Atoi(cmp.Or(query.Get("limit"), "3")) // The default
	if err != nil {
		return nil, apiError{http.StatusBadRequest, "Bad Request"}
	}
	words := strings.Fields(strings.ToLower(query.Get("query")))
	var hubs []object
	for _, kind := range []string{"movie", "show"} {
		var found []object
		for _, item := range p.items {
			title := strings.Fields(strings.ToLower(item.Title))
			missing := slices.ContainsFunc(words, func(word string) bool { return !slices.Contains(title, word) })
			if item.kind == kind && !missing && len(found) < limit {
				found = append(found, item.metadata(query.Get("includeGuids") == "1"))
			}
		}
		hub := object{"type": kind, "size": len(found)}
		if len(found) > 0 {
			hub["Metadata"] = found
		}
		hubs = append(hubs, hub)
	}
	return plexList("Hub", hubs), nil
}

// listHistory lists the plays of all users, oldest first unless asked otherwise.
func (p *Plex) listHistory(r *http.Request) (any, error) {
	type play struct {
		PlexPlay
		item *plexItem
	}
	var plays []play
	for _, item := range p.items {
		for _, one := range item.Plays {
			plays = append(plays, play{one, item})
		}
	}
	slices.SortStableFunc(plays, func(a, b play) int { return a.At.Compare(b.At) })

	query := r.URL.Query()
	switch query.Get("sort") {
	case "":
	case "viewedAt:desc":
		slices.Reverse(plays)
	default:
		return nil, apiError{http.StatusNotImplemented, "testlab: this order is not implemented"}
	}
	start, err := strconv.Atoi(cmp.Or(query.Get("X-Plex-Container-Start"), "0"))
	if err != nil {
		return nil, apiError{http.StatusBadRequest, "Bad Request"}
	}
	size, err := strconv.Atoi(cmp.Or(query.Get("X-Plex-Container-Size"), strconv.Itoa(len(plays))))
	if err != nil {
		return nil, apiError{http.StatusBadRequest, "Bad Request"}
	}

	page := plays[min(start, len(plays)):min(start+size, len(plays))]
	container := object{"size": len(page), "totalSize": len(plays), "offset": start}
	entries := make([]object, len(page))
	for i, one := range page {
		entry := object{
			"type": one.item.kind, "ratingKey": one.item.key, "title": one.item.Title,
			"viewedAt": one.At.Unix(), "accountID": slices.Index(p.users, one.User) + 1,
			"librarySectionID": strconv.Itoa(one.item.library),
		}
		if one.item.kind == "show" { // People play episodes, which only name their show in a path
			show := one.item.key
			season := fmt.Sprintf("%s%02d", show, one.Season)
			entry["type"], entry["title"] = "episode", fmt.Sprintf("Episode %d", one.Episode)
			entry["ratingKey"] = fmt.Sprintf("%s%02d", season, one.Episode)
			entry["index"], entry["parentIndex"] = one.Episode, one.Season
			entry["parentKey"] = "/library/metadata/" + season
			entry["grandparentKey"], entry["grandparentTitle"] = "/library/metadata/"+show, one.item.Title
		}
		entry["key"] = fmt.Sprintf("/library/metadata/%v", entry["ratingKey"])
		entries[i] = entry
	}
	if len(entries) > 0 {
		container["Metadata"] = entries
	}
	return object{"MediaContainer": container}, nil
}
