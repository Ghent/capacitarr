package engine

import (
	"cmp"
	"slices"
	"strings"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
)

// Candidate is what has one place in the ranking: a movie, a show, an artist, a book,
// or all of those that collections link.
type Candidate struct {
	// Items are what was scored, in the order of the ranking. The last one is the most
	// worth keeping, so it decides the score and the place of the candidate.
	Items []EvaluatedItem
	// Collections are why the items go together. It is empty for a single item.
	Collections []Collection
	// Groups are what can be deleted, in this order.
	Groups []Group
}

// Score returns the score of the item that is most worth keeping.
func (c Candidate) Score() float64 {
	return c.Items[len(c.Items)-1].Score
}

// Group is deleted completely or not at all.
type Group struct {
	// Items are what the apps delete: seasons, or whole movies, shows, artists, and
	// books. The size of a show is without the seasons of the groups before it.
	Items []integrations.MediaItem
	Keep  Keep
}

// Keep says why a group must stay. Without a reason, it may be deleted.
type Keep struct {
	Reason KeepReason
	Title  string // Of the item or collection that is the reason
}

// KeepReason is why something must stay.
type KeepReason string

// The reasons to keep a group.
const (
	KeepRule         KeepReason = "rule"          // An "always keep" rule
	KeepSnoozed      KeepReason = "snoozed"       // The user snoozed or saved it
	KeepScore        KeepReason = "score"         // Nothing speaks for deleting it
	KeepLatestSeason KeepReason = "latest_season" // See WholeShows
	KeepUnknownItem  KeepReason = "unknown_item"  // The library does not have all items of the collection
	KeepDisk         KeepReason = "disk"          // The run may not delete from the disk, see Target
)

// Collection is a collection of a server that deletes them as a whole. Two with the same
// name are different ones.
type Collection struct {
	IntegrationID uint
	ID            string
	Name          string
	Items         map[string]bool // Movies, shows, artists, and books, by db.ItemKey
}

// WholeShows says what happens to a show when only its latest season is left. The user
// chooses it for each Sonarr.
type WholeShows string

// The choices for whole shows. Any other value means WholeShowsIfUnmonitored.
const (
	WholeShowsNever         WholeShows = "never" // Always keep the latest season
	WholeShowsIfUnmonitored WholeShows = "if_unmonitored"
	WholeShowsIfNeeded      WholeShows = "if_needed"
)

func (w WholeShows) mayDelete(show integrations.MediaItem) bool {
	return w == WholeShowsIfNeeded || w != WholeShowsNever && !show.Monitored
}

// RankingInput is everything that decides what may be deleted, and in which order.
type RankingInput struct {
	Items       []integrations.MediaItem // The whole library, on every disk. Shows and their seasons.
	Collections []Collection
	Rules       []db.CustomRule
	Weights     map[string]int
	Tiebreaker  string
	Context     *EvaluationContext
	Snoozed     map[string]bool     // Movies, shows, artists, and books, by db.ItemKey
	WholeShows  map[uint]WholeShows // By integration
}

// Rank scores the library and groups what is deleted together. What should go first
// comes first. Everything about shows, seasons, and collections is decided here, so that
// the code after it only needs to know groups.
func (e *Evaluator) Rank(in RankingInput) []Candidate {
	itemRules, seasonRules := splitRules(in.Rules)
	g := grouping{
		library:     make(map[string]bool),
		seasonRules: seasonRules,
		snoozed:     in.Snoozed,
		wholeShows:  in.WholeShows,
		seasons:     make(map[string][]integrations.MediaItem),
	}
	var scored []integrations.MediaItem
	for _, item := range in.Items {
		if item.Type == integrations.MediaTypeSeason {
			show := db.ItemKey(item.IntegrationID, item.ShowExternalID)
			g.seasons[show] = append(g.seasons[show], item)
		} else {
			g.library[itemKey(item)] = true
			scored = append(scored, item)
		}
	}
	for _, seasons := range g.seasons {
		slices.SortFunc(seasons, func(a, b integrations.MediaItem) int { return cmp.Compare(a.SeasonNumber, b.SeasonNumber) })
	}

	candidates := link(e.Evaluate(scored, in.Weights, itemRules, in.Tiebreaker, in.Context).Items, in.Collections)
	for i, c := range candidates {
		if len(c.Collections) == 0 {
			candidates[i].Groups = g.groupsOf(c.Items[0])
		} else {
			candidates[i].Groups = []Group{g.together(c)}
		}
	}
	return candidates
}

// splitRules separates the rules about a single season from the others. They can only
// keep a season, because seasons have no score.
func splitRules(rules []db.CustomRule) (items, seasons []db.CustomRule) {
	for _, rule := range rules {
		if strings.EqualFold(rule.Field, "seasoncount") { // Compares the number of a season
			seasons = append(seasons, rule)
		} else {
			items = append(items, rule)
		}
	}
	return items, seasons
}

// link makes one candidate of all items that collections link, directly or through other
// items. The items must be in the order of the ranking, and the candidates are too.
func link(items []EvaluatedItem, collections []Collection) []Candidate {
	index := make(map[string]int, len(items))
	parent := make([]int, len(items))
	for i, ev := range items {
		index[itemKey(ev.Item)] = i
		parent[i] = i
	}
	// find returns the last item that is linked to an item so far.
	find := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}

	members := make([]int, len(collections)) // One item of each collection, or -1
	for n, c := range collections {
		members[n] = -1
		if len(c.Items) < 2 {
			continue // There is nothing to keep together
		}
		for key := range c.Items {
			if i, known := index[key]; known {
				if members[n] < 0 {
					members[n] = i
				}
				a, b := find(i), find(members[n])
				parent[min(a, b)] = max(a, b)
			}
		}
	}

	candidates := make([]Candidate, len(items)) // At the place of their last item
	for i, ev := range items {
		c := &candidates[find(i)]
		c.Items = append(c.Items, ev)
	}
	for n, i := range members {
		if i >= 0 {
			c := &candidates[find(i)]
			c.Collections = append(c.Collections, collections[n])
		}
	}
	return slices.DeleteFunc(candidates, func(c Candidate) bool { return len(c.Items) == 0 })
}

// grouping is what decides how the items of a candidate are deleted.
type grouping struct {
	library     map[string]bool                     // Keys of everything that was scored
	seasons     map[string][]integrations.MediaItem // By the key of the show, oldest first
	seasonRules []db.CustomRule
	snoozed     map[string]bool
	wholeShows  map[uint]WholeShows
}

// groupsOf returns what can be deleted of a single item, in this order.
func (g grouping) groupsOf(ev EvaluatedItem) []Group {
	keep := g.keepItem(ev)
	if ev.Item.Type != integrations.MediaTypeShow {
		return []Group{{Items: []integrations.MediaItem{ev.Item}, Keep: keep}}
	}

	seasons := g.seasons[itemKey(ev.Item)]
	if len(seasons) == 0 {
		seasons = []integrations.MediaItem{ev.Item} // Only has specials, which count as one season
	}
	mayDeleteShow := g.wholeShows[ev.Item.IntegrationID].mayDelete(ev.Item)
	groups := make([]Group, 0, len(seasons))
	show := ev.Item // What is left of it at the end
	for i, season := range seasons {
		group := Group{Items: []integrations.MediaItem{season}, Keep: keep}
		latest := i == len(seasons)-1
		if group.Keep.Reason == "" {
			if protected, _, _, _ := applyRules(season, g.seasonRules); protected {
				group.Keep = Keep{KeepRule, season.Title}
			} else if latest && !mayDeleteShow {
				group.Keep = Keep{KeepLatestSeason, season.Title}
			}
		}
		groups = append(groups, group)
		if !latest {
			show.SizeBytes -= season.SizeBytes
		}
	}
	if !slices.ContainsFunc(groups, func(g Group) bool { return g.Keep.Reason != "" }) {
		last := &groups[len(groups)-1]
		show.SizeBytes = max(show.SizeBytes, last.Items[0].SizeBytes)
		last.Items[0] = show // The specials go too
	}
	return groups
}

// together returns the group of a candidate that collections link. If anything of its
// items must stay, all of it stays.
func (g grouping) together(c Candidate) Group {
	var all Group
	for _, collection := range c.Collections {
		for key := range collection.Items {
			if !g.library[key] {
				all.Keep = Keep{KeepUnknownItem, collection.Name}
			}
		}
	}
	for _, ev := range c.Items {
		all.Items = append(all.Items, ev.Item)
		for _, group := range g.groupsOf(ev) {
			if all.Keep.Reason == "" {
				all.Keep = group.Keep
			}
		}
	}
	return all
}

// keepItem says why nothing of an item may be deleted.
func (g grouping) keepItem(ev EvaluatedItem) Keep {
	switch {
	case ev.IsProtected:
		return Keep{KeepRule, ev.Item.Title}
	case g.snoozed[itemKey(ev.Item)]:
		return Keep{KeepSnoozed, ev.Item.Title}
	case ev.Score <= 0:
		return Keep{KeepScore, ev.Item.Title}
	}
	return Keep{}
}

func itemKey(item integrations.MediaItem) string {
	return db.ItemKey(item.IntegrationID, item.ExternalID)
}
