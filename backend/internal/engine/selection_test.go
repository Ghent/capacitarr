package engine

import (
	"crypto/sha3"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
)

// describe lists what was selected, such as "Serenity; Firefly S1, Firefly S2". Items
// that are deleted together are joined with a plus sign.
func describe(s Selection) string {
	candidates := make([]string, 0, len(s.Candidates))
	for _, c := range s.Candidates {
		groups := make([]string, 0, len(c.Groups))
		for _, g := range c.Groups {
			titles := make([]string, 0, len(g.Items))
			for _, item := range g.Items {
				titles = append(titles, item.Title)
			}
			groups = append(groups, strings.Join(titles, "+"))
		}
		candidates = append(candidates, strings.Join(groups, ", "))
	}
	return strings.Join(candidates, "; ")
}

func allHere(integrations.MediaItem) Place { return PlaceHere }

func TestSelect(t *testing.T) {
	firefly := testShow("Firefly", 1, 10, 20, 30)
	monitored := slices.Clone(firefly)
	monitored[3].Monitored = true
	serenity := testMovie("Serenity", 2, 10)
	serenity2 := testMovie("Serenity 2", 5, 10)
	serenity3 := testMovie("Serenity 3", 8, 10)
	other := testMovie("Serenity: The Other One", 3, 10)
	trilogy := testCollection("Serenity Collection", serenity, serenity2, serenity3)
	library := func(items ...any) []integrations.MediaItem {
		var all []integrations.MediaItem
		for _, i := range items {
			switch i := i.(type) {
			case integrations.MediaItem:
				all = append(all, i)
			case []integrations.MediaItem:
				all = append(all, i...)
			}
		}
		return all
	}

	tests := []struct {
		name    string
		input   RankingInput
		target  Target
		want    string
		missing int64
	}{
		// Shows
		{"seasons go oldest first, until there is enough space",
			RankingInput{Items: library(firefly, serenity)}, Target{Bytes: 30}, "Firefly S1, Firefly S2", 0},
		{"the next item follows when the latest season has to stay",
			RankingInput{Items: library(monitored, serenity)}, Target{Bytes: 40}, "Firefly S1, Firefly S2; Serenity", 0},
		{"an unmonitored show goes completely",
			RankingInput{Items: library(firefly, serenity)}, Target{Bytes: 31}, "Firefly S1, Firefly S2, Firefly", 0},
		{"the latest season always stays",
			RankingInput{Items: library(firefly), WholeShows: map[uint]WholeShows{testSonarr: WholeShowsNever}},
			Target{Bytes: 100}, "Firefly S1, Firefly S2", 70},
		{"a monitored show goes completely if needed",
			RankingInput{Items: library(monitored), WholeShows: map[uint]WholeShows{testSonarr: WholeShowsIfNeeded}},
			Target{Bytes: 100}, "Firefly S1, Firefly S2, Firefly", 39},
		{"the setting of another Sonarr does not count",
			RankingInput{Items: library(monitored), WholeShows: map[uint]WholeShows{9: WholeShowsIfNeeded}},
			Target{Bytes: 100}, "Firefly S1, Firefly S2", 70},
		{"an unmonitored show that only has specials goes",
			RankingInput{Items: library(firefly[3])}, Target{Bytes: 1}, "Firefly", 0},
		{"a monitored show that only has specials stays",
			RankingInput{Items: library(monitored[3])}, Target{Bytes: 1}, "", 1},
		{"a season without its show stays, because it has no score",
			RankingInput{Items: library(firefly[0])}, Target{Bytes: 1}, "", 1},

		// Rules and snoozes
		{"a rule for a show keeps all of it",
			RankingInput{Items: library(firefly, serenity), Rules: []db.CustomRule{testRule(testSonarr, "title", "==", "Firefly", "always_keep")}},
			Target{Bytes: 1}, "Serenity", 0},
		{"a rule for a season keeps only that one, and the show stays",
			RankingInput{Items: library(firefly), Rules: []db.CustomRule{testRule(testSonarr, "seasoncount", "==", "2", "always_keep")}},
			Target{Bytes: 100}, "Firefly S1, Firefly S3", 60},
		{"a rule for a season does not match the show",
			RankingInput{Items: library(firefly), Rules: []db.CustomRule{testRule(testSonarr, "seasonCount", "<", "1", "always_keep")}},
			Target{Bytes: 10}, "Firefly S1", 0},
		{"a rule cannot prefer to keep a season, because it has no score",
			RankingInput{Items: library(firefly, serenity), Rules: []db.CustomRule{testRule(testSonarr, "seasoncount", ">", "0", "prefer_keep")}},
			Target{Bytes: 10}, "Firefly S1", 0},
		{"a snooze applies to the whole show",
			RankingInput{Items: library(firefly, serenity), Snoozed: map[string]bool{itemKey(firefly[3]): true}},
			Target{Bytes: 1}, "Serenity", 0},
		{"media with a score of 0 stays",
			RankingInput{Items: library(testMovie("Serenity", 10, 10))}, Target{Bytes: 1}, "", 1},

		// Collections
		{"a collection goes when it is the turn of its last item, and completely",
			RankingInput{Items: library(serenity, serenity2, serenity3, other), Collections: []Collection{trilogy}},
			Target{Bytes: 11}, "Serenity: The Other One; Serenity+Serenity 2+Serenity 3", 0},
		{"a collection is not needed if others are enough",
			RankingInput{Items: library(serenity, serenity2, serenity3, other), Collections: []Collection{trilogy}},
			Target{Bytes: 10}, "Serenity: The Other One", 0},
		{"a rule for one item keeps the collection",
			RankingInput{Items: library(serenity, serenity2, other), Collections: []Collection{testCollection("A", serenity, serenity2)},
				Rules: []db.CustomRule{testRule(testRadarr, "title", "==", "Serenity 2", "always_keep")}},
			Target{Bytes: 11}, "Serenity: The Other One", 1},
		{"a snooze of one item keeps the collection",
			RankingInput{Items: library(serenity, serenity2, other), Collections: []Collection{testCollection("A", serenity, serenity2)},
				Snoozed: map[string]bool{itemKey(serenity): true}},
			Target{Bytes: 11}, "Serenity: The Other One", 1},
		{"a score of 0 for one item keeps the collection",
			RankingInput{Items: library(serenity, testMovie("Serenity 2", 10, 10)),
				Collections: []Collection{testCollection("A", serenity, serenity2)}},
			Target{Bytes: 1}, "", 1},
		{"a season that has to stay keeps the collection",
			RankingInput{Items: library(monitored, serenity), Collections: []Collection{testCollection("A", monitored[3], serenity)}},
			Target{Bytes: 1}, "", 1},
		{"a collection with a show that may go is deleted completely",
			RankingInput{Items: library(firefly, serenity), Collections: []Collection{testCollection("A", firefly[3], serenity)}},
			Target{Bytes: 1}, "Firefly+Serenity", 0},
		{"an item that is not in the library keeps the collection",
			RankingInput{Items: library(serenity, serenity2), Collections: []Collection{trilogy}}, Target{Bytes: 1}, "", 1},
		{"collections that share an item count as one",
			RankingInput{Items: library(serenity, serenity2, serenity3, other),
				Collections: []Collection{testCollection("A", serenity, serenity2), testCollection("B", serenity3, serenity2)}},
			Target{Bytes: 20}, "Serenity: The Other One; Serenity+Serenity 2+Serenity 3", 0},
		{"collections with the same name are not the same",
			RankingInput{Items: library(serenity, serenity2, serenity3, other),
				Collections: []Collection{testCollection("A", serenity, other), testCollection("A", serenity2, serenity3)}},
			Target{Bytes: 1}, "Serenity+Serenity: The Other One", 0},
		{"a collection with one item changes nothing",
			RankingInput{Items: library(firefly), Collections: []Collection{testCollection("A", firefly[3])}},
			Target{Bytes: 10}, "Firefly S1", 0},

		// Disks and what is deleted anyway
		{"media on other disks does not free space here",
			RankingInput{Items: library(serenity, other)},
			Target{Bytes: 20, PlaceOf: func(i integrations.MediaItem) Place {
				return map[string]Place{"Serenity": PlaceElsewhere, other.Title: PlaceHere}[i.Title]
			}}, other.Title, 10},
		{"a collection takes its items on other disks along, but only counts the ones here",
			RankingInput{Items: library(serenity, serenity2, other), Collections: []Collection{testCollection("A", serenity, other)}},
			Target{Bytes: 20, PlaceOf: func(i integrations.MediaItem) Place {
				return map[string]Place{"Serenity": PlaceElsewhere, "Serenity 2": PlaceHere, other.Title: PlaceHere}[i.Title]
			}}, "Serenity+Serenity: The Other One; Serenity 2", 0},
		{"a disk that the run may not delete from keeps the collection",
			RankingInput{Items: library(serenity, serenity2, other), Collections: []Collection{testCollection("A", serenity, other)}},
			Target{Bytes: 20, PlaceOf: func(i integrations.MediaItem) Place {
				return map[string]Place{"Serenity 2": PlaceHere, other.Title: PlaceHere}[i.Title]
			}}, "Serenity 2", 10},
		{"what waits counts, whatever its place in the ranking",
			RankingInput{Items: library(serenity, serenity2, serenity3)},
			Target{Bytes: 20, Waiting: map[string]bool{itemKey(serenity3): true}}, "Serenity", 0},
		{"the next season follows the one that waits",
			RankingInput{Items: library(firefly)},
			Target{Bytes: 11, Waiting: map[string]bool{itemKey(firefly[0]): true}}, "Firefly S2", 0},
		{"what waits does not count if it has to stay",
			RankingInput{Items: library(serenity, serenity2), Snoozed: map[string]bool{itemKey(serenity): true}},
			Target{Bytes: 10, Waiting: map[string]bool{itemKey(serenity): true}}, "Serenity 2", 0},
		{"a collection does not wait if only a part of it does",
			RankingInput{Items: library(serenity, serenity2), Collections: []Collection{testCollection("A", serenity, serenity2)}},
			Target{Bytes: 1, Waiting: map[string]bool{itemKey(serenity): true}}, "Serenity+Serenity 2", 0},
		{"nothing is selected if no space is needed",
			RankingInput{Items: library(serenity)}, Target{}, "", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.input.Weights, tt.input.Context = ratingOnly(), allActiveCtx()
			if tt.target.PlaceOf == nil {
				tt.target.PlaceOf = allHere
			}
			got := Select(NewEvaluator().Rank(tt.input), tt.target)
			if describe(got) != tt.want || got.Missing != tt.missing {
				t.Errorf("selected %q, missing %d, want %q, missing %d", describe(got), got.Missing, tt.want, tt.missing)
			}
		})
	}
}

// choices is a source of random numbers that are the same for the same seed.
type choices struct{ stream *sha3.SHAKE }

func newChoices(seed int) choices {
	stream := sha3.NewSHAKE128()
	fmt.Fprint(stream, seed)
	return choices{stream}
}

// below returns a number from 0 to n-1. n can be up to 65536.
func (c choices) below(n int) int {
	var b [2]byte
	if _, err := c.stream.Read(b[:]); err != nil {
		panic(err)
	}
	return (int(b[0])<<8 | int(b[1])) % n
}

func (c choices) size() int64 { return int64(1 + c.below(60)) }

// rating can be 10, which has a score of 0.
func (c choices) rating() float64 { return float64(1+c.below(100)) / 10 }

// randomLibrary returns a library with movies, shows, and collections in any combination.
func randomLibrary(r choices) RankingInput {
	in := RankingInput{
		Weights: ratingOnly(), Context: allActiveCtx(), Snoozed: make(map[string]bool),
		WholeShows: map[uint]WholeShows{testSonarr: []WholeShows{"", WholeShowsNever, WholeShowsIfNeeded}[r.below(3)]},
		Rules: []db.CustomRule{
			testRule(testRadarr, "year", "==", "1", "always_keep"), testRule(testSonarr, "year", "==", "1", "always_keep"),
			testRule(testSonarr, "seasoncount", "==", fmt.Sprint(r.below(12)), "always_keep"),
		},
	}
	var scored []integrations.MediaItem
	add := func(items []integrations.MediaItem) {
		item := &items[len(items)-1]
		item.Monitored = r.below(2) == 0
		if r.below(10) == 0 {
			item.Year = 1
		}
		in.Snoozed[itemKey(*item)] = r.below(10) == 0
		in.Items = append(in.Items, items...)
		scored = append(scored, *item)
	}
	for i := range r.below(20) {
		add([]integrations.MediaItem{testMovie(fmt.Sprint("Serenity ", i), r.rating(), r.size())})
	}
	for i := range r.below(8) {
		sizes := make([]int64, r.below(8))
		for j := range sizes {
			sizes[j] = r.size()
		}
		add(testShow(fmt.Sprint("Firefly ", i), r.rating(), sizes...))
	}
	for i := range in.Items {
		j := r.below(i + 1)
		in.Items[i], in.Items[j] = in.Items[j], in.Items[i]
	}
	for i := range r.below(5) {
		var members []integrations.MediaItem
		for range r.below(6) {
			if len(scored) > 0 {
				members = append(members, scored[r.below(len(scored))])
			}
		}
		in.Collections = append(in.Collections, testCollection(fmt.Sprint("Collection ", i), members...))
	}
	return in
}

// TestSelect_RandomLibraries checks the rules that always have to hold. It works out
// from the input alone what may be deleted, without the groups.
func TestSelect_RandomLibraries(t *testing.T) {
	for seed := range 5000 {
		r := newChoices(seed)
		in := randomLibrary(r)
		blocked := r.below(25)
		target := Target{Bytes: int64(r.below(600)), Waiting: make(map[string]bool), PlaceOf: func(i integrations.MediaItem) Place {
			if strings.HasSuffix(strings.Split(i.Title, " S")[0], fmt.Sprint(" ", blocked)) {
				return PlaceBlocked
			}
			return PlaceHere
		}}
		checkSelection(t, in, target, Select(NewEvaluator().Rank(in), target))
		if t.Failed() {
			t.Fatalf("seed %d", seed)
		}
	}
}

func checkSelection(t *testing.T, in RankingInput, target Target, got Selection) {
	t.Helper()
	gone := make(map[string]bool)
	var freed, last int64
	for _, c := range got.Candidates {
		for _, g := range c.Groups {
			last = 0
			for _, item := range g.Items {
				if gone[itemKey(item)] {
					t.Errorf("%s was selected twice", item.Title)
				}
				gone[itemKey(item)] = true
				last += item.SizeBytes
			}
			freed += last
		}
	}
	if freed > 0 && freed-last >= target.Bytes {
		t.Error("went on after there was enough space")
	}
	if got.Missing != max(target.Bytes-freed, 0) {
		t.Errorf("missing %d, want %d", got.Missing, target.Bytes-freed)
	}

	// The seasons of a show are gone if it is. Its size counts only once.
	var size int64
	seasons := make(map[string][]integrations.MediaItem)
	for _, item := range in.Items {
		show := db.ItemKey(item.IntegrationID, item.ShowExternalID)
		if item.Type == integrations.MediaTypeSeason {
			seasons[show] = append(seasons[show], item)
			if gone[itemKey(item)] && !gone[show] {
				size += item.SizeBytes
			}
		} else if gone[itemKey(item)] {
			size += item.SizeBytes
		}
	}
	if size != freed {
		t.Errorf("freed %d, but the deleted media had %d", freed, size)
	}

	seasonRule := in.Rules[2].Value
	for _, item := range in.Items {
		key := itemKey(item)
		if item.Type == integrations.MediaTypeSeason {
			if gone[key] && fmt.Sprint(item.SeasonNumber) == seasonRule {
				t.Errorf("%s has a rule", item.Title)
			}
			continue
		}
		touched := gone[key]
		ofShow := seasons[key]
		slices.SortFunc(ofShow, func(a, b integrations.MediaItem) int { return a.SeasonNumber - b.SeasonNumber })
		older := "" // The first season that could go, but does not
		for i, s := range ofShow {
			ruled := fmt.Sprint(s.SeasonNumber) == seasonRule
			if gone[itemKey(s)] {
				touched = true
				if older != "" {
					t.Errorf("%s goes before %s", s.Title, older)
				}
				if i == len(ofShow)-1 && !in.WholeShows[testSonarr].mayDelete(item) {
					t.Errorf("%s is the latest season and has to stay", s.Title)
				}
			} else if !ruled && older == "" {
				older = s.Title
			}
			if ruled && gone[key] {
				t.Errorf("%s was deleted with a season that has a rule", item.Title)
			}
		}
		if gone[key] && item.Type == integrations.MediaTypeShow && !in.WholeShows[testSonarr].mayDelete(item) {
			t.Errorf("%s was deleted completely", item.Title)
		}
		if touched && (item.Year == 1 || in.Snoozed[key] || item.Rating == 10 || target.PlaceOf(item) == PlaceBlocked) {
			t.Errorf("%s has to stay", item.Title)
		}
	}
	for _, c := range in.Collections {
		members := slices.Collect(maps.Keys(c.Items))
		for _, key := range members {
			touched := gone[key] || slices.ContainsFunc(seasons[key], func(s integrations.MediaItem) bool { return gone[itemKey(s)] })
			if len(members) > 1 && touched && slices.ContainsFunc(members, func(k string) bool { return !gone[k] }) {
				t.Errorf("%s was split", c.Name)
			}
		}
	}
}

// BenchmarkRankAndSelect uses a very large library: 50,000 movies, 10,000 shows with 5
// seasons each, and 5,000 collections.
func BenchmarkRankAndSelect(b *testing.B) {
	r := newChoices(1)
	in := RankingInput{Weights: ratingOnly(), Context: allActiveCtx()}
	for i := range 50000 {
		in.Items = append(in.Items, testMovie(fmt.Sprint("Serenity ", i), r.rating(), r.size()))
	}
	for i := range 10000 {
		in.Items = append(in.Items, testShow(fmt.Sprint("Firefly ", i), r.rating(), 10, 20, 30, 40, 50)...)
	}
	for i := range 5000 {
		in.Collections = append(in.Collections, testCollection(fmt.Sprint(i), in.Items[r.below(50000)], in.Items[r.below(50000)], in.Items[r.below(50000)]))
	}
	for b.Loop() {
		Select(NewEvaluator().Rank(in), Target{Bytes: 1 << 40, PlaceOf: allHere})
	}
}
