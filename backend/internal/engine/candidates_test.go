package engine

import (
	"fmt"
	"slices"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
)

// The integrations of the test libraries.
const (
	testSonarr uint = iota + 1
	testRadarr
	testPlex
)

// The rating alone decides the ranking here: 1 goes first, and 10 has a score of 0.
func ratingOnly() map[string]int { return isolatedWeights("rating", 10) }

func testMovie(title string, rating float64, size int64) integrations.MediaItem {
	return integrations.MediaItem{
		IntegrationID: testRadarr, ExternalID: title, Type: integrations.MediaTypeMovie,
		Title: title, Rating: rating, SizeBytes: size,
	}
}

// testShow returns an unmonitored show with seasons of these sizes, from season 1 on.
// Its specials have a size of 1.
func testShow(title string, rating float64, seasons ...int64) []integrations.MediaItem {
	show := integrations.MediaItem{
		IntegrationID: testSonarr, ExternalID: title, Type: integrations.MediaTypeShow,
		Title: title, Rating: rating, SizeBytes: 1,
	}
	items := make([]integrations.MediaItem, 0, len(seasons)+1)
	for i, size := range seasons {
		show.SizeBytes += size
		items = append(items, integrations.MediaItem{
			IntegrationID: testSonarr, ExternalID: fmt.Sprintf("%s-s%d", title, i+1), Type: integrations.MediaTypeSeason,
			Title: fmt.Sprintf("%s S%d", title, i+1), ShowTitle: title, ShowExternalID: title, SeasonNumber: i + 1, SizeBytes: size,
		})
	}
	return append(items, show)
}

func testCollection(name string, items ...integrations.MediaItem) Collection {
	c := Collection{IntegrationID: testPlex, ID: name, Name: name, Items: make(map[string]bool)}
	for _, item := range items {
		c.Items[itemKey(item)] = true
	}
	return c
}

func testRule(integrationID uint, field, operator, value, effect string) db.CustomRule {
	return db.CustomRule{ID: 1, Enabled: true, IntegrationID: &integrationID, Field: field, Operator: operator, Value: value, Effect: effect}
}

// TestRank_KeepReasons checks what the user is told about media that has to stay.
func TestRank_KeepReasons(t *testing.T) {
	monitored := testShow("Firefly", 1, 10, 20)
	monitored[2].Monitored = true
	serenity, zero := testMovie("Serenity", 2, 10), testMovie("Serenity 2", 10, 10)
	blocked := func(i integrations.MediaItem) Place {
		if i.Title == serenity.Title {
			return PlaceBlocked
		}
		return PlaceHere
	}

	tests := []struct {
		name  string
		input RankingInput
		want  Keep // Of the last group
	}{
		{"rule", RankingInput{Items: monitored, Rules: []db.CustomRule{testRule(testSonarr, "title", "==", "Firefly", "always_keep")}}, Keep{KeepRule, "Firefly"}},
		{"rule for a season", RankingInput{Items: monitored, Rules: []db.CustomRule{testRule(testSonarr, "seasoncount", "==", "2", "always_keep")}}, Keep{KeepRule, "Firefly S2"}},
		{"snooze", RankingInput{Items: monitored, Snoozed: map[string]bool{itemKey(monitored[2]): true}}, Keep{KeepSnoozed, "Firefly"}},
		{"score", RankingInput{Items: []integrations.MediaItem{zero}}, Keep{KeepScore, "Serenity 2"}},
		{"latest season", RankingInput{Items: monitored}, Keep{KeepLatestSeason, "Firefly S2"}},
		{"disk", RankingInput{Items: []integrations.MediaItem{serenity}}, Keep{KeepDisk, "Serenity"}},
		{"item of a collection", RankingInput{
			Items:       append(slices.Clone(monitored), testMovie("Serenity 3", 5, 10)),
			Collections: []Collection{testCollection("A", monitored[2], testMovie("Serenity 3", 5, 10))},
		}, Keep{KeepLatestSeason, "Firefly S2"}},
		{"unknown item of a collection", RankingInput{
			Items:       []integrations.MediaItem{testMovie("Serenity 3", 5, 10)},
			Collections: []Collection{testCollection("A", serenity, testMovie("Serenity 3", 5, 10))},
		}, Keep{KeepUnknownItem, "A"}},
		{"nothing", RankingInput{Items: testShow("Firefly", 1, 10, 20)}, Keep{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.input.Weights, tt.input.Context = ratingOnly(), allActiveCtx()
			ranked := NewEvaluator().Rank(tt.input)
			groups := ranked[len(ranked)-1].Groups
			if got := (Target{PlaceOf: blocked}).Keep(groups[len(groups)-1]); got != tt.want {
				t.Errorf("keep = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestRank_SeasonOrder checks that the number of a season decides, not its place in the
// answer of Sonarr or its name.
func TestRank_SeasonOrder(t *testing.T) {
	items := testShow("Firefly", 1, slices.Repeat([]int64{10}, 11)...)
	slices.Reverse(items)
	ranked := NewEvaluator().Rank(RankingInput{Items: items, Weights: ratingOnly(), Context: allActiveCtx()})
	want := "Firefly S1, Firefly S2, Firefly S3, Firefly S4, Firefly S5, Firefly S6, Firefly S7, Firefly S8, Firefly S9, Firefly S10, Firefly"
	if got := describe(Selection{Candidates: ranked}); got != want {
		t.Errorf("order = %q, want %q", got, want)
	}
}

// TestRank_WholeShowSize checks that the seasons and the rest of a show add up to its
// size, with the specials. Sonarr can also report less for a show than for its seasons.
func TestRank_WholeShowSize(t *testing.T) {
	for _, tt := range []struct{ show, rest int64 }{{100, 70}, {40, 20}} {
		items := testShow("Firefly", 1, 10, 20, 20)
		items[3].SizeBytes = tt.show
		groups := NewEvaluator().Rank(RankingInput{Items: items, Weights: ratingOnly(), Context: allActiveCtx()})[0].Groups
		if got := groups[2].Items[0]; got.Type != integrations.MediaTypeShow || got.SizeBytes != tt.rest {
			t.Errorf("rest of a show with %d bytes = %s with %d, want the show with %d", tt.show, got.Type, got.SizeBytes, tt.rest)
		}
	}
}

// TestRank_CollectionsOfCandidate checks that a candidate has every collection that links
// its items, in the order of the input.
func TestRank_CollectionsOfCandidate(t *testing.T) {
	a, b, c := testMovie("Serenity", 2, 10), testMovie("Serenity 2", 3, 10), testMovie("Serenity 3", 4, 10)
	input := RankingInput{
		Items: []integrations.MediaItem{a, b, c}, Weights: ratingOnly(), Context: allActiveCtx(),
		Collections: []Collection{testCollection("B", b, c), testCollection("Alone", a), testCollection("A", a, b)},
	}
	ranked := NewEvaluator().Rank(input)
	names := make([]string, 0, len(ranked[0].Collections))
	for _, collection := range ranked[0].Collections {
		names = append(names, collection.Name)
	}
	if len(ranked) != 1 || !slices.Equal(names, []string{"B", "A"}) {
		t.Errorf("%d candidates with collections %q, want one with B and A", len(ranked), names)
	}
	if got := ranked[0].Score(); got != ranked[0].Items[2].Score || ranked[0].Items[2].Item.Title != "Serenity 3" {
		t.Errorf("score = %v, want the one of the item most worth keeping", got)
	}
}

// TestRank_SingleItemsLikeBefore checks that media without seasons and collections keeps
// its place, whatever decides between equal scores.
func TestRank_SingleItemsLikeBefore(t *testing.T) {
	for seed := range 200 {
		in := randomLibrary(newChoices(seed))
		in.Collections = nil
		in.Items = slices.DeleteFunc(in.Items, func(i integrations.MediaItem) bool { return i.IntegrationID == testSonarr })
		for method := range db.ValidTiebreakerMethods {
			in.Tiebreaker = method
			before := NewEvaluator().Evaluate(in.Items, in.Weights, in.Rules, method, in.Context).Items
			ranked := NewEvaluator().Rank(in)
			if len(ranked) != len(before) {
				t.Fatalf("%d candidates, want %d", len(ranked), len(before))
			}
			for i, c := range ranked {
				if c.Items[0].Item.Title != before[i].Item.Title || c.Score() != before[i].Score {
					t.Fatalf("seed %d, %s: place %d has %s, want %s", seed, method, i, c.Items[0].Item.Title, before[i].Item.Title)
				}
			}
		}
	}
}
