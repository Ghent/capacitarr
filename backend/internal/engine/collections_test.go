package engine

import (
	"reflect"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
)

func TestMatchCollections(t *testing.T) {
	withTMDb := func(item integrations.MediaItem, id int) integrations.MediaItem {
		item.TMDbID = id
		return item
	}
	serenity := withTMDb(testMovie("Serenity", 1, 10), 16320)
	serenity2 := withTMDb(testMovie("Serenity 2", 2, 10), 16321)
	inOtherRadarr := serenity
	inOtherRadarr.IntegrationID = 9
	firefly := testShow("Firefly", 1, 10, 20)
	for i := range firefly {
		firefly[i].TMDbID = 16320 // TMDb numbers movies and shows separately
	}
	library := append([]integrations.MediaItem{serenity, serenity2, inOtherRadarr}, firefly...)

	movie := func(id string, tmdbID int) integrations.CollectionItem {
		return integrations.CollectionItem{ID: id, TMDb: integrations.NewTMDbKey(integrations.MediaTypeMovie, tmdbID)}
	}
	show := integrations.CollectionItem{ID: "f1", TMDb: integrations.NewTMDbKey(integrations.MediaTypeShow, 16320)}
	tests := []struct {
		name       string
		collection integrations.Collection
		want       []string
	}{
		{"an app only means its own items",
			integrations.Collection{IntegrationID: testRadarr, Items: []integrations.CollectionItem{{ID: "Serenity"}, {ID: "Serenity 2"}}},
			[]string{itemKey(serenity), itemKey(serenity2)}},
		{"a movie of a media server can be in several apps",
			integrations.Collection{IntegrationID: testPlex, Items: []integrations.CollectionItem{movie("1", 16320), movie("2", 16321)}},
			[]string{itemKey(serenity), itemKey(inOtherRadarr), itemKey(serenity2)}},
		{"a show is the show, not its seasons or the movie with its number",
			integrations.Collection{IntegrationID: testPlex, Items: []integrations.CollectionItem{show}},
			[]string{itemKey(firefly[2])}},
		{"items that the library does not have stay under their own key",
			integrations.Collection{IntegrationID: testPlex, Items: []integrations.CollectionItem{movie("1", 16320), movie("2", 5), {ID: "3"}}},
			[]string{itemKey(serenity), itemKey(inOtherRadarr), db.ItemKey(testPlex, "2"), db.ItemKey(testPlex, "3")}},
		{"a movie that its own app no longer has is not the one of another app",
			integrations.Collection{IntegrationID: testRadarr, Items: []integrations.CollectionItem{{ID: "Serenity 3"}}},
			[]string{db.ItemKey(testRadarr, "Serenity 3")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.collection.ID, tt.collection.Name = "c1", "Space Westerns"
			want := Collection{IntegrationID: tt.collection.IntegrationID, ID: "c1", Name: "Space Westerns", Items: make(map[string]bool)}
			for _, key := range tt.want {
				want.Items[key] = true
			}
			if got := MatchCollections([]integrations.Collection{tt.collection}, library); !reflect.DeepEqual(got, []Collection{want}) {
				t.Errorf("collections = %+v\nwant %+v", got, want)
			}
		})
	}
}

// TestMatchCollections_KeepsUnknownItems checks that a movie that only the media server
// has keeps its collection.
func TestMatchCollections_KeepsUnknownItems(t *testing.T) {
	serenity := testMovie("Serenity", 1, 10)
	serenity.TMDbID = 16320
	library := []integrations.MediaItem{serenity}
	collections := MatchCollections([]integrations.Collection{{IntegrationID: testPlex, ID: "c1", Name: "Space Westerns", Items: []integrations.CollectionItem{
		{ID: "1", TMDb: integrations.NewTMDbKey(integrations.MediaTypeMovie, 16320)}, {ID: "2"},
	}}}, library)
	ranked := NewEvaluator().Rank(RankingInput{Items: library, Collections: collections, Weights: ratingOnly(), Context: allActiveCtx()})
	if got, want := ranked[0].Groups[0].Keep, (Keep{KeepUnknownItem, "Space Westerns"}); got != want {
		t.Errorf("keep = %+v, want %+v", got, want)
	}
}
