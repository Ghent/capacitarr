package orchestrator

import (
	"errors"
	"slices"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/engine"
	"capacitarr/internal/integrations"
	"capacitarr/internal/services"
)

// Collection deletion is on for these sources, and off for all others.
const (
	arrID         uint = 1
	mediaServerID uint = 2
	collectionOff uint = 3
)

type collectionSettings struct{}

func (collectionSettings) GetByID(id uint) (*db.IntegrationConfig, error) {
	return &db.IntegrationConfig{ID: id, CollectionDeletion: id != collectionOff}, nil
}

// arrStub knows only its own collections, like Radarr. It returns the movies without
// the data that Capacitarr adds from other apps.
type arrStub struct {
	stubDeleter
	collections map[string][]integrations.MediaItem
}

func (a arrStub) ResolveCollectionMembers(item integrations.MediaItem) ([]integrations.MediaItem, error) {
	return a.collections[item.Collections[0]], nil
}

func inCollections(item integrations.MediaItem, sources map[string][]uint, names ...string) integrations.MediaItem {
	item.Collections, item.CollectionSources = names, make(map[string][]uint)
	for _, name := range names {
		item.CollectionSources[name] = sources[name]
	}
	return item
}

// deletedFrom runs auto mode on a disk that must free 10 GiB. Larger movies go first.
func deletedFrom(t *testing.T, arr arrStub, snoozed string, rules []db.CustomRule, items ...integrations.MediaItem) []string {
	t.Helper()
	group := db.DiskGroup{
		ID: 1, DiskNumber: 1, MountPath: "/data", Mode: db.ModeAuto,
		TotalBytes: 100 << 30, UsedBytes: 90 << 30, ThresholdPct: 85, TargetPct: 80,
	}
	registry := integrations.NewIntegrationRegistry()
	registry.Register(arrID, arr)
	del := &capturingDeletion{}
	o := New(Deps{
		Approval: &snoozeApproval{keys: map[string]bool{db.ItemKey(arrID, snoozed): true}},
		Deletion: del, Integrations: collectionSettings{}, Bus: &stubPublisher{},
	})
	o.EvaluateDiskGroup(
		NewRunAccumulator(), group, onlyDisk(group), items, registry, 1,
		db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc}, map[string]int{"file_size": 10}, rules,
		&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
	)
	return sortedCopy(del.titles)
}

// A collection is kept as a whole if one of its items must stay. Its other items must
// not be deleted either, not even as part of another collection.
func TestEvaluateDiskGroup_KeepsItemsOfAKeptCollection(t *testing.T) {
	sources := map[string][]uint{"Kept": {mediaServerID}, "Other": {mediaServerID}}
	kept := []integrations.MediaItem{
		inCollections(sizedMovie("In both", "both", 7), sources, "Kept", "Other"),
		inCollections(sizedMovie("Snoozed", "snoozed", 1), sources, "Kept"),
	}
	single := sizedMovie("Single", "single", 5)

	tests := []struct {
		name  string
		items []integrations.MediaItem
	}{
		{"the kept collection comes up first", []integrations.MediaItem{
			inCollections(sizedMovie("In kept", "in-kept", 9), sources, "Kept"),
			inCollections(sizedMovie("In other", "in-other", 2), sources, "Other"),
		}},
		{"the shared movie comes up first", []integrations.MediaItem{
			inCollections(sizedMovie("In other", "in-other", 2), sources, "Other"),
		}},
		{"the other collection comes up first", []integrations.MediaItem{
			inCollections(sizedMovie("In other", "in-other", 9), sources, "Other"),
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := deletedFrom(t, arrStub{}, "snoozed", nil, slices.Concat(tt.items, kept, []integrations.MediaItem{single})...)
			if !slices.Equal(got, []string{"Single"}) {
				t.Errorf("deleted %q, want only the movie that is in no collection", got)
			}
		})
	}
}

// If a movie is in two collections and only one may be deleted as a whole, exactly
// that one must go.
func TestEvaluateDiskGroup_DeletesTheRightCollection(t *testing.T) {
	sources := map[string][]uint{"Off": {collectionOff}, "On": {mediaServerID}}
	shared := inCollections(sizedMovie("Shared", "shared", 9), sources, "Off", "On")
	inOff := inCollections(sizedMovie("In off", "in-off", 2), sources, "Off")
	inOn := inCollections(sizedMovie("In on", "in-on", 3), sources, "On")
	arr := arrStub{collections: map[string][]integrations.MediaItem{"Off": {shared, inOff}}}

	if got := deletedFrom(t, arr, "", nil, shared, inOff, inOn); !slices.Equal(got, []string{"In on", "Shared"}) {
		t.Errorf("deleted %q, want only the collection that may be deleted", got)
	}
}

// Servers can have collections with the same name, but the user turns collection deletion
// on for each of them (#209).
func TestEvaluateDiskGroup_IgnoresServersThatAreOff(t *testing.T) {
	const name = "Serenity Collection"
	in := func(title string, size int64, servers ...uint) integrations.MediaItem {
		return inCollections(sizedMovie(title, title, size), map[string][]uint{name: servers}, name)
	}
	for _, tt := range []struct {
		name  string
		items []integrations.MediaItem
		want  []string
	}{
		{"another server is off", []integrations.MediaItem{in("On", 12, mediaServerID), in("Off", 3, collectionOff)}, []string{"On"}},
		{"in both", []integrations.MediaItem{in("On", 12, mediaServerID), in("Both", 3, mediaServerID, collectionOff), in("Off", 2, collectionOff)}, []string{"Both", "On"}},
		{"in both, and it comes up first", []integrations.MediaItem{in("Both", 12, mediaServerID, collectionOff), in("On", 3, mediaServerID), in("Off", 2, collectionOff)}, []string{"Both", "On"}},
		{"not in the app's own collection", []integrations.MediaItem{in("On", 12, mediaServerID), in("On 2", 3, mediaServerID)}, []string{"On", "On 2"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// The app has a collection with this name too, but it is not one of the sources.
			arr := arrStub{collections: map[string][]integrations.MediaItem{name: {tt.items[0], sizedMovie("Of the app", "of-the-app", 1)}}}
			items := append(slices.Clone(tt.items), sizedMovie("Of the app", "of-the-app", 1))
			if got := deletedFrom(t, arr, "", nil, items...); !slices.Equal(got, tt.want) {
				t.Errorf("deleted %q, want %q", got, tt.want)
			}
		})
	}
}

// The *arr apps do not know who watched a movie, so rules must be checked with the
// data from the library.
func TestEvaluateDiskGroup_ChecksRulesWithLibraryData(t *testing.T) {
	sources := map[string][]uint{"Serenity Collection": {arrID}}
	first := inCollections(sizedMovie("Serenity", "1", 12), sources, "Serenity Collection")
	second := inCollections(sizedMovie("Serenity 2", "2", 3), sources, "Serenity Collection")
	arr := arrStub{collections: map[string][]integrations.MediaItem{"Serenity Collection": {first, second}}}
	second.PlayCount = 5
	integrationID := arrID
	rules := []db.CustomRule{{IntegrationID: &integrationID, Field: "playcount", Operator: ">", Value: "0", Effect: "always_keep", Enabled: true}}

	if got := deletedFrom(t, arr, "", rules, first, second); len(got) != 0 {
		t.Errorf("deleted %q, want the collection to be kept", got)
	}
}

type failingDeletion struct{ capturingDeletion }

func (d *failingDeletion) QueueFromEngine(req services.EngineDeleteRequest) error {
	_ = d.capturingDeletion.QueueFromEngine(req)
	return errors.New("not now")
}

// An error is temporary. The next run tries the same movie again, so no other movie
// has to go instead.
func TestEvaluateDiskGroup_FailedItemIsNotReplaced(t *testing.T) {
	group := db.DiskGroup{
		ID: 1, DiskNumber: 1, MountPath: "/data", Mode: db.ModeAuto,
		TotalBytes: 100 << 30, UsedBytes: 90 << 30, ThresholdPct: 85, TargetPct: 80,
	}
	del := &failingDeletion{}
	o := New(Deps{Approval: &stubApproval{}, Deletion: del, Integrations: &stubIntegrations{}, Bus: &stubPublisher{}})
	o.EvaluateDiskGroup(
		NewRunAccumulator(), group, onlyDisk(group),
		[]integrations.MediaItem{sizedMovie("Serenity", "1", 12), sizedMovie("Serenity 2", "2", 11)}, registryWithDeleter(), 1,
		db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc}, map[string]int{"file_size": 10}, nil,
		&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
	)
	if !slices.Equal(del.titles, []string{"Serenity"}) {
		t.Errorf("tried to delete %q, want only the first movie", del.titles)
	}
}
