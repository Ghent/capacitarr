package orchestrator

import (
	"errors"
	"slices"
	"sort"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/engine"
	"capacitarr/internal/events"
	"capacitarr/internal/integrations"
	"capacitarr/internal/services"
)

type stubDeletion struct {
	calls  int
	failAt int
}

func (s *stubDeletion) QueueFromEngine(_ services.EngineDeleteRequest) error {
	s.calls++
	if s.failAt > 0 && s.calls >= s.failAt {
		return services.ErrDeletionQueueFull
	}
	return nil
}

type stubApproval struct {
	cleared int
	saveErr error
}

func (s *stubApproval) ClearQueueForDiskGroup(uint) (int, error) {
	s.cleared++
	return 0, nil
}
func (s *stubApproval) ListSnoozedKeys(uint) (map[string]bool, error) {
	return map[string]bool{}, nil
}
func (s *stubApproval) BulkUpsertPending([]db.ApprovalQueueItem) (int, int, error) {
	return 0, 0, s.saveErr
}
func (s *stubApproval) ReconcileQueue(uint, map[string]bool) (int, error) { return 0, nil }

type stubPublisher struct {
	events []events.Event
}

func (s *stubPublisher) Publish(event events.Event) {
	s.events = append(s.events, event)
}

func twoGBItem(title string) integrations.MediaItem {
	return integrations.MediaItem{
		Title:      title,
		ExternalID: title,
		Type:       integrations.MediaTypeMovie,
		Path:       "/data/" + title,
		SizeBytes:  2 * 1024 * 1024 * 1024,
	}
}

func TestDispatchFiltered_StopsOnQueueFull(t *testing.T) {
	del := &stubDeletion{failAt: 2}
	o := New(Deps{
		Approval: &stubApproval{},
		Deletion: del,
		Bus:      &stubPublisher{},
	})
	ectx := &evaluationContext{
		group: db.DiskGroup{ID: 1, Mode: db.ModeDryRun, DiskNumber: 1, MountPath: "/data"},
		acc:   NewRunAccumulator(),
		groupAcc: &GroupAccumulator{
			MountPath: "/data",
			Mode:      db.ModeDryRun,
		},
		collections:            make(map[collectionKey]*collection),
		integrationConfigCache: make(map[uint]*db.IntegrationConfig),
		snoozedKeys:            map[string]bool{},
	}
	filtered := []engine.EvaluatedItem{
		{Item: twoGBItem("A"), Score: 0.9},
		{Item: twoGBItem("B"), Score: 0.8},
		{Item: twoGBItem("C"), Score: 0.7},
		{Item: twoGBItem("D"), Score: 0.6},
		{Item: twoGBItem("Not needed"), Score: 0.5},
	}

	queued, _ := o.dispatchFiltered(ectx, filtered, &skipStats{}, 8*1024*1024*1024)
	if queued != 1 {
		t.Errorf("queued = %d, want 1", queued)
	}
	if del.calls != 2 {
		t.Errorf("QueueFromEngine calls = %d, want 2 (stop after first full)", del.calls)
	}
	if !ectx.queueFull {
		t.Error("expected queueFull to be set")
	}
	if ectx.groupAcc.QueueFullSkipped != 3 {
		t.Errorf("QueueFullSkipped = %d, want 3 (failed item + remaining 2)", ectx.groupAcc.QueueFullSkipped)
	}
	if ectx.groupAcc.Candidates != 1 {
		t.Errorf("Candidates = %d, want 1", ectx.groupAcc.Candidates)
	}
}

// Without the event, the run only reports its candidates, and the empty approval queue
// is a mystery (#203).
func TestEvaluateDiskGroup_ShowsThatApprovalItemsWereNotSaved(t *testing.T) {
	bus := &stubPublisher{}
	o := New(Deps{
		Approval: &stubApproval{saveErr: errors.New("disk I/O error")}, Deletion: &stubDeletion{},
		Integrations: &stubIntegrations{}, Bus: bus,
	})
	group := sunsetEscalateGroup()
	group.Mode = db.ModeApproval
	o.EvaluateDiskGroup(
		NewRunAccumulator(), group, onlyDisk(group),
		[]integrations.MediaItem{sizedMovie("Serenity", "m-1", 12), sizedMovie("Serenity 2", "m-2", 4)}, registryWithDeleter(), 1,
		db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc}, map[string]int{"file_size": 10}, nil,
		&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
	)
	var got []string
	for _, event := range bus.events {
		if e, ok := event.(events.EngineErrorEvent); ok {
			got = append(got, e.EventMessage())
		}
	}
	const want = "Engine error: failed to save 2 approval items for /data: disk I/O error"
	if !slices.Equal(got, []string{want}) {
		t.Errorf("published %q, want %q", got, want)
	}
}

func TestEvaluateDiskGroup_QueueFullStopsDispatch(t *testing.T) {
	del := &stubDeletion{failAt: 2}
	bus := &stubPublisher{}
	o := New(Deps{
		Approval: &stubApproval{},
		Deletion: del,
		Bus:      bus,
	})

	const gib int64 = 1024 * 1024 * 1024
	group := db.DiskGroup{
		ID:         1,
		DiskNumber: 1, MountPath: "/data",
		TotalBytes:   10 * gib,
		UsedBytes:    9 * gib,
		ThresholdPct: 80,
		TargetPct:    20,
		Mode:         db.ModeDryRun,
	}
	items := []integrations.MediaItem{
		twoGBItem("One"),
		twoGBItem("Two"),
		twoGBItem("Three"),
		twoGBItem("Four"),
		twoGBItem("Five"),
	}
	acc := NewRunAccumulator()
	evalCtx := &engine.EvaluationContext{
		ActiveIntegrationTypes: map[integrations.IntegrationType]bool{},
	}

	queued := o.EvaluateDiskGroup(
		acc, group, onlyDisk(group), items, integrations.NewIntegrationRegistry(), 1,
		db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc},
		map[string]int{"file_size": 10},
		nil,
		evalCtx,
	)
	if queued != 1 {
		t.Errorf("queued = %d, want 1", queued)
	}
	if del.calls != 2 {
		t.Errorf("QueueFromEngine calls = %d, want 2", del.calls)
	}
	ga := acc.Groups[group.ID]
	if ga == nil {
		t.Fatal("expected group accumulator")
	}
	if ga.QueueFullSkipped == 0 {
		t.Error("expected QueueFullSkipped > 0")
	}
}

// A full disk must only admit items that are on it. Deleting from a disk with a
// similar name, or from a nested mount, would free nothing on this one.
func TestEvaluateDiskGroup_AdmitsOnlyItemsOnItsDisk(t *testing.T) {
	const gib int64 = 1024 * 1024 * 1024
	var layout db.DiskLayout
	for _, mount := range []string{"/media", "/media/tv", "/media/tv2"} {
		layout.Disks = append(layout.Disks, db.DiskID{MountPath: mount, Number: 1})
	}
	item := func(title, path string) integrations.MediaItem {
		it := twoGBItem(title)
		it.Path = path
		return it
	}
	items := []integrations.MediaItem{
		item("Serenity", "/media/movies/Serenity"),
		item("Firefly", "/media/tv/Firefly"),
		item("Firefly 2", "/media/tv2/Firefly"),
	}
	for mount, want := range map[string]string{"/media": "Serenity", "/media/tv": "Firefly", "/media/tv2": "Firefly 2"} {
		t.Run(mount, func(t *testing.T) {
			del := &capturingDeletion{}
			o := New(Deps{Approval: &stubApproval{}, Deletion: del, Bus: &stubPublisher{}})
			group := db.DiskGroup{
				ID: 1, DiskNumber: 1, MountPath: mount, Mode: db.ModeDryRun,
				TotalBytes: 10 * gib, UsedBytes: 9 * gib, ThresholdPct: 80, TargetPct: 20,
			}
			o.EvaluateDiskGroup(
				NewRunAccumulator(), group, Disks{Layout: layout, Groups: []db.DiskGroup{group}}, items, integrations.NewIntegrationRegistry(), 1,
				db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc}, map[string]int{"file_size": 10}, nil,
				&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
			)
			if len(del.titles) != 1 || del.titles[0] != want {
				t.Errorf("admitted %v, want only %q", del.titles, want)
			}
		})
	}
}

type capturingDeletion struct {
	titles []string
	reqs   []services.EngineDeleteRequest
}

func (s *capturingDeletion) QueueFromEngine(req services.EngineDeleteRequest) error {
	s.titles = append(s.titles, req.Item.Title)
	s.reqs = append(s.reqs, req)
	return nil
}

type capturingSunset struct {
	review        services.SunsetReview
	titles        []string
	items         []db.SunsetQueueItem
	held          map[string]bool
	heldSize      int64
	heldErr       error
	release       services.SunsetRelease
	escalateErr   error
	escalateCalls int
}

func (s *capturingSunset) ListSunsettedKeys(uint) (held map[string]db.SunsetQueueItem, saved map[string]bool, err error) {
	held = make(map[string]db.SunsetQueueItem)
	for key := range s.held {
		held[key] = db.SunsetQueueItem{IntegrationID: 1, SizeBytes: s.heldSize}
	}
	return held, nil, s.heldErr
}

func (s *capturingSunset) BulkQueueSunset(items []db.SunsetQueueItem, _ services.SunsetDeps) (int, error) {
	for _, it := range items {
		s.titles = append(s.titles, it.MediaName)
		s.items = append(s.items, it)
	}
	return len(items), nil
}

func (s *capturingSunset) Review(uint, services.SunsetCheck, services.SunsetDeps) (services.SunsetReview, error) {
	return s.review, nil
}
func (s *capturingSunset) Escalate(uint, int64, services.SunsetDeps) (services.SunsetRelease, error) {
	s.escalateCalls++
	return s.release, s.escalateErr
}

type stubDeleter struct{}

func (stubDeleter) DeleteMediaItem(integrations.MediaItem, integrations.DeleteOptions) error {
	return nil
}

func registryWithDeleter() *integrations.IntegrationRegistry {
	reg := integrations.NewIntegrationRegistry()
	reg.Register(1, stubDeleter{})
	return reg
}

func sunsetEscalateGroup() db.DiskGroup {
	sunsetPct := 70.0
	const gib int64 = 1024 * 1024 * 1024
	return db.DiskGroup{
		ID:         1,
		DiskNumber: 1, MountPath: "/data",
		TotalBytes:   100 * gib,
		UsedBytes:    90 * gib, // 90% — above escalateAt (85)
		ThresholdPct: 85,
		TargetPct:    75,
		SunsetPct:    &sunsetPct,
		Mode:         db.ModeSunset,
	}
}

func sizedMovie(title, externalID string, sizeGiB int64) integrations.MediaItem {
	const gib int64 = 1024 * 1024 * 1024
	return integrations.MediaItem{
		Title:         title,
		Type:          integrations.MediaTypeMovie,
		Path:          "/data/" + title,
		SizeBytes:     sizeGiB * gib,
		IntegrationID: 1,
		ExternalID:    externalID,
		Rating:        3,
	}
}

type snoozeApproval struct {
	stubApproval
	keys map[string]bool
}

func (s *snoozeApproval) ListSnoozedKeys(uint) (map[string]bool, error) {
	if s.keys == nil {
		return map[string]bool{}, nil
	}
	return s.keys, nil
}

type stubIntegrations struct {
	collectionDeletion bool
}

func (s *stubIntegrations) GetByID(id uint) (*db.IntegrationConfig, error) {
	return &db.IntegrationConfig{ID: id, CollectionDeletion: s.collectionDeletion}, nil
}

func sameCandidateLibrary() (db.DiskGroup, []integrations.MediaItem, db.PreferenceSet, map[string]int, *engine.EvaluationContext) {
	const gib int64 = 1024 * 1024 * 1024
	sunsetPct := 70.0
	group := db.DiskGroup{
		ID:         1,
		DiskNumber: 1, MountPath: "/data",
		TotalBytes:   100 * gib,
		UsedBytes:    90 * gib, // 90% — above dry-run evaluateAt (85) and sunset evaluateAt (70)
		ThresholdPct: 85,
		TargetPct:    75,
		SunsetPct:    &sunsetPct,
	}
	items := []integrations.MediaItem{
		{
			Title: "Serenity", Type: integrations.MediaTypeMovie,
			Path: "/data/Serenity", SizeBytes: 2 * gib,
			IntegrationID: 1, ExternalID: "m-serenity", Rating: 3,
		},
		{
			Title: "Firefly The Movie", Type: integrations.MediaTypeMovie,
			Path: "/data/Firefly The Movie", SizeBytes: 2 * gib,
			IntegrationID: 1, ExternalID: "m-ftm", Rating: 3,
		},
		{
			Title: "Firefly", Type: integrations.MediaTypeShow,
			Path: "/data/Firefly", SizeBytes: 2 * gib,
			IntegrationID: 1, ExternalID: "s-firefly", Rating: 3,
		},
		{
			Title: "Firefly - Season 1", Type: integrations.MediaTypeSeason, ShowTitle: "Firefly", ShowExternalID: "s-firefly",
			Path: "/data/Firefly/S1", SizeBytes: 1 * gib,
			IntegrationID: 1, ExternalID: "s-firefly-1", Rating: 3,
		},
		{
			Title: "Firefly - Season 2", Type: integrations.MediaTypeSeason, ShowTitle: "Firefly", ShowExternalID: "s-firefly",
			Path: "/data/Firefly/S2", SizeBytes: 1 * gib,
			IntegrationID: 1, ExternalID: "s-firefly-2", Rating: 3,
		},
		{
			Title: "Skip Me", Type: integrations.MediaTypeMovie,
			Path: "/data/Skip Me", SizeBytes: 2 * gib,
			IntegrationID: 1, ExternalID: "m-skip", Rating: 3,
		},
		{
			Title: "The Avengers", Type: integrations.MediaTypeMovie,
			Path: "/data/The Avengers", SizeBytes: 1 * gib,
			IntegrationID: 1, ExternalID: "m-avengers", Rating: 3,
			Collections: []string{"MCU"}, CollectionSources: map[string][]uint{"MCU": {1}},
		},
		{
			Title: "Iron Man", Type: integrations.MediaTypeMovie,
			Path: "/data/Iron Man", SizeBytes: 1 * gib,
			IntegrationID: 1, ExternalID: "m-ironman", Rating: 3,
			Collections: []string{"MCU"}, CollectionSources: map[string][]uint{"MCU": {1}},
		},
	}
	prefs := db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc, SunsetDays: 30}
	weights := map[string]int{"file_size": 10}
	evalCtx := &engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}}
	return group, items, prefs, weights, evalCtx
}

func sortedCopy(titles []string) []string {
	out := append([]string(nil), titles...)
	sort.Strings(out)
	return out
}

// TestEvaluateDiskGroup_DryRunAndSunsetAdmitSameTitles verifies that dry-run and
// sunset select the same titles from the same library. Show-level Firefly is deduped
// (seasons exist), Skip Me is snoozed, MCU expands on both presets.
func TestEvaluateDiskGroup_DryRunAndSunsetAdmitSameTitles(t *testing.T) {
	group, items, prefs, weights, evalCtx := sameCandidateLibrary()
	approval := &snoozeApproval{keys: map[string]bool{
		db.ItemKey(1, "m-skip"): true,
	}}
	integrationsSvc := &stubIntegrations{collectionDeletion: true}
	registry := integrations.NewIntegrationRegistry()

	dryDel := &capturingDeletion{}
	dryGroup := group
	dryGroup.Mode = db.ModeDryRun
	dryOrch := New(Deps{
		Approval:     approval,
		Deletion:     dryDel,
		Integrations: integrationsSvc,
		Bus:          &stubPublisher{},
	})
	dryOrch.EvaluateDiskGroup(NewRunAccumulator(), dryGroup, onlyDisk(dryGroup), items, registry, 1, prefs, weights, nil, evalCtx)

	sunCap := &capturingSunset{}
	sunGroup := group
	sunGroup.Mode = db.ModeSunset
	sunOrch := New(Deps{
		Approval:     approval,
		Deletion:     &stubDeletion{},
		Integrations: integrationsSvc,
		Sunset:       sunCap,
		Bus:          &stubPublisher{},
	})
	sunOrch.EvaluateDiskGroup(NewRunAccumulator(), sunGroup, onlyDisk(sunGroup), items, registry, 1, prefs, weights, nil, evalCtx)

	dryTitles := sortedCopy(dryDel.titles)
	sunTitles := sortedCopy(sunCap.titles)
	if len(dryTitles) == 0 {
		t.Fatal("dry-run admitted no titles")
	}
	if len(sunTitles) == 0 {
		t.Fatal("sunset admitted no titles")
	}
	if len(dryTitles) != len(sunTitles) {
		t.Fatalf("admitted count differs: dry-run %v sunset %v", dryTitles, sunTitles)
	}
	for i := range dryTitles {
		if dryTitles[i] != sunTitles[i] {
			t.Fatalf("admitted titles differ at %d: dry-run %v sunset %v", i, dryTitles, sunTitles)
		}
	}

	admitted := map[string]bool{}
	for _, title := range dryTitles {
		admitted[title] = true
	}
	if admitted["Firefly"] {
		t.Error("show-level Firefly should be deduped when seasons exist")
	}
	if admitted["Skip Me"] {
		t.Error("snoozed Skip Me should not be admitted")
	}
	if !admitted["The Avengers"] || !admitted["Iron Man"] {
		t.Errorf("collection expand should admit both MCU members, got %v", dryTitles)
	}

	var sawCollectionGroup bool
	for _, item := range sunCap.items {
		if item.MediaName == "The Avengers" || item.MediaName == "Iron Man" {
			if item.CollectionGroup != "MCU" {
				t.Errorf("%s CollectionGroup = %q, want MCU", item.MediaName, item.CollectionGroup)
			}
			sawCollectionGroup = true
		}
	}
	if !sawCollectionGroup {
		t.Error("expected sunset holds for expanded MCU members")
	}
}

func TestEvaluateDiskGroup_SunsetMisconfigured(t *testing.T) {
	bus := &stubPublisher{}
	o := New(Deps{
		Approval: &stubApproval{},
		Deletion: &stubDeletion{},
		Sunset:   &capturingSunset{},
		Bus:      bus,
	})
	const gib int64 = 1024 * 1024 * 1024
	group := db.DiskGroup{
		ID:         1,
		DiskNumber: 1, MountPath: "/data",
		TotalBytes:   100 * gib,
		UsedBytes:    90 * gib,
		ThresholdPct: 85,
		TargetPct:    75,
		Mode:         db.ModeSunset,
	}
	queued := o.EvaluateDiskGroup(
		NewRunAccumulator(), group, onlyDisk(group), []integrations.MediaItem{twoGBItem("One")},
		integrations.NewIntegrationRegistry(), 1,
		db.PreferenceSet{}, map[string]int{"file_size": 10}, nil,
		&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
	)
	if queued != 0 {
		t.Errorf("queued = %d, want 0", queued)
	}
	if len(bus.events) != 1 {
		t.Fatalf("events = %d, want 1 SunsetMisconfigured", len(bus.events))
	}
	if _, ok := bus.events[0].(events.SunsetMisconfiguredEvent); !ok {
		t.Errorf("event type %T, want SunsetMisconfiguredEvent", bus.events[0])
	}
}

func TestEvaluateDiskGroup_SunsetBelowEvaluateAtKeepsHolds(t *testing.T) {
	approval := &stubApproval{}
	sun := &capturingSunset{}
	o := New(Deps{
		Approval: approval,
		Deletion: &stubDeletion{},
		Sunset:   sun,
		Bus:      &stubPublisher{},
	})
	const gib int64 = 1024 * 1024 * 1024
	sunsetPct := 70.0
	group := db.DiskGroup{
		ID:         1,
		DiskNumber: 1, MountPath: "/data",
		TotalBytes:   100 * gib,
		UsedBytes:    50 * gib,
		ThresholdPct: 85,
		TargetPct:    75,
		SunsetPct:    &sunsetPct,
		Mode:         db.ModeSunset,
	}
	acc := NewRunAccumulator()
	queued := o.EvaluateDiskGroup(
		acc, group, onlyDisk(group), []integrations.MediaItem{twoGBItem("One")},
		integrations.NewIntegrationRegistry(), 1,
		db.PreferenceSet{SunsetDays: 30}, map[string]int{"file_size": 10}, nil,
		&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
	)
	o.SettleApprovals(acc)
	if queued != 0 {
		t.Errorf("queued = %d, want 0", queued)
	}
	if len(sun.titles) != 0 {
		t.Errorf("sunset admitted %v, want none below evaluateAt", sun.titles)
	}
	if approval.cleared != 0 {
		t.Errorf("ClearQueueForDiskGroup called %d times, want 0 (sunset keeps holds)", approval.cleared)
	}
}

// TestEvaluateDiskGroup_SunsetEscalateStep3_LiveAdmitsUnheld covers the
// last resort: already-held items fill the hold-budget prefix (and are
// not re-held), escalate steps 1–2 do not meet target, and unheld extras
// from the same scored set are live-admitted with EnqueuedMode sunset.
func TestEvaluateDiskGroup_SunsetEscalateStep3_LiveAdmitsUnheld(t *testing.T) {
	sun := &capturingSunset{
		held: map[string]bool{
			db.ItemKey(1, "held-a"): true,
			db.ItemKey(1, "held-b"): true,
		},
	}
	del := &capturingDeletion{}
	bus := &stubPublisher{}
	o := New(Deps{
		Approval:     &stubApproval{},
		Deletion:     del,
		Integrations: &stubIntegrations{},
		Sunset:       sun,
		Bus:          bus,
	})

	items := []integrations.MediaItem{
		sizedMovie("HeldA", "held-a", 12),
		sizedMovie("HeldB", "held-b", 12),
		sizedMovie("ExtraA", "extra-a", 8),
		sizedMovie("ExtraB", "extra-b", 8),
	}
	queued := o.EvaluateDiskGroup(
		NewRunAccumulator(), sunsetEscalateGroup(), onlyDisk(sunsetEscalateGroup()), items, registryWithDeleter(), 1,
		db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc, SunsetDays: 30},
		map[string]int{"file_size": 10}, nil,
		&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
	)

	if len(sun.titles) != 0 {
		t.Errorf("sunset admitted holds %v, want none (prefix already held)", sun.titles)
	}
	live := sortedCopy(del.titles)
	if len(live) != 2 || live[0] != "ExtraA" || live[1] != "ExtraB" {
		t.Fatalf("step 3 live titles = %v, want ExtraA ExtraB", del.titles)
	}
	if queued != 2 {
		t.Errorf("queued = %d, want 2 (step 3 live extras)", queued)
	}
	for i, req := range del.reqs {
		if req.EnqueuedMode != db.ModeSunset {
			t.Errorf("req[%d].EnqueuedMode = %q, want %q", i, req.EnqueuedMode, db.ModeSunset)
		}
		if req.ForceDryRun {
			t.Errorf("req[%d].ForceDryRun = true, want live", i)
		}
	}

	var sawEscalated bool
	for _, ev := range bus.events {
		if e, ok := ev.(events.SunsetEscalatedEvent); ok {
			sawEscalated = true
			if e.ItemsExpired != 2 {
				t.Errorf("SunsetEscalated ItemsExpired = %d, want 2", e.ItemsExpired)
			}
		}
	}
	if !sawEscalated {
		t.Error("expected SunsetEscalatedEvent for step 3")
	}
}

func TestEvaluateDiskGroup_SunsetEscalateStep3_SkipsHeldAndSnoozed(t *testing.T) {
	sun := &capturingSunset{
		held: map[string]bool{
			db.ItemKey(1, "held-a"): true,
			db.ItemKey(1, "held-b"): true,
		},
	}
	del := &capturingDeletion{}
	o := New(Deps{
		Approval: &snoozeApproval{keys: map[string]bool{
			db.ItemKey(1, "snooze"): true,
		}},
		Deletion:     del,
		Integrations: &stubIntegrations{},
		Sunset:       sun,
		Bus:          &stubPublisher{},
	})

	items := []integrations.MediaItem{
		sizedMovie("HeldA", "held-a", 12),
		sizedMovie("HeldB", "held-b", 12),
		sizedMovie("SnoozeMe", "snooze", 10),
		sizedMovie("ExtraA", "extra-a", 8),
	}
	o.EvaluateDiskGroup(
		NewRunAccumulator(), sunsetEscalateGroup(), onlyDisk(sunsetEscalateGroup()), items, registryWithDeleter(), 1,
		db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc, SunsetDays: 30},
		map[string]int{"file_size": 10}, nil,
		&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
	)

	if len(del.titles) != 1 || del.titles[0] != "ExtraA" {
		t.Fatalf("step 3 live titles = %v, want [ExtraA]", del.titles)
	}
}

func TestEvaluateDiskGroup_SunsetEscalateStep3_SkipWhenHeldSetUnknown(t *testing.T) {
	sun := &capturingSunset{heldErr: errors.New("sunset keys unavailable")}
	del := &capturingDeletion{}
	o := New(Deps{
		Approval:     &stubApproval{},
		Deletion:     del,
		Integrations: &stubIntegrations{},
		Sunset:       sun,
		Bus:          &stubPublisher{},
	})

	items := []integrations.MediaItem{
		sizedMovie("HeldA", "held-a", 12),
		sizedMovie("ExtraA", "extra-a", 8),
	}
	queued := o.EvaluateDiskGroup(
		NewRunAccumulator(), sunsetEscalateGroup(), onlyDisk(sunsetEscalateGroup()), items, registryWithDeleter(), 1,
		db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc, SunsetDays: 30},
		map[string]int{"file_size": 10}, nil,
		&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
	)

	if sun.escalateCalls != 1 {
		t.Errorf("Escalate calls = %d, want 1 (steps 1–2 still run)", sun.escalateCalls)
	}
	if len(del.titles) != 0 {
		t.Errorf("step 3 live titles = %v, want none when held set unknown", del.titles)
	}
	if queued != 0 {
		t.Errorf("queued = %d, want 0", queued)
	}
}

func TestEvaluateDiskGroup_SunsetEscalateStep3_NoLiveWhenStepsMeetTarget(t *testing.T) {
	const gib int64 = 1024 * 1024 * 1024
	sun := &capturingSunset{
		held: map[string]bool{
			db.ItemKey(1, "held-a"): true,
			db.ItemKey(1, "held-b"): true,
		},
		release: services.SunsetRelease{Freed: 15 * gib, Queued: 2},
	}
	del := &capturingDeletion{}
	o := New(Deps{
		Approval:     &stubApproval{},
		Deletion:     del,
		Integrations: &stubIntegrations{},
		Sunset:       sun,
		Bus:          &stubPublisher{},
	})

	items := []integrations.MediaItem{
		sizedMovie("HeldA", "held-a", 12),
		sizedMovie("HeldB", "held-b", 12),
		sizedMovie("ExtraA", "extra-a", 8),
	}
	queued := o.EvaluateDiskGroup(
		NewRunAccumulator(), sunsetEscalateGroup(), onlyDisk(sunsetEscalateGroup()), items, registryWithDeleter(), 1,
		db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc, SunsetDays: 30},
		map[string]int{"file_size": 10}, nil,
		&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
	)

	if len(del.titles) != 0 {
		t.Errorf("step 3 live titles = %v, want none when steps 1–2 meet target", del.titles)
	}
	if queued != 2 {
		t.Errorf("queued = %d, want 2 (escalate releases only)", queued)
	}
}

func TestEvaluateDiskGroup_SunsetEscalateStep3_SameFilterExpand(t *testing.T) {
	sun := &capturingSunset{
		held: map[string]bool{
			db.ItemKey(1, "held-a"): true,
			db.ItemKey(1, "held-b"): true,
		},
	}
	del := &capturingDeletion{}
	o := New(Deps{
		Approval: &snoozeApproval{keys: map[string]bool{
			db.ItemKey(1, "m-skip"): true,
		}},
		Deletion:     del,
		Integrations: &stubIntegrations{collectionDeletion: true},
		Sunset:       sun,
		Bus:          &stubPublisher{},
	})

	items := []integrations.MediaItem{
		sizedMovie("HeldA", "held-a", 12),
		sizedMovie("HeldB", "held-b", 12),
		{
			Title: "Firefly", Type: integrations.MediaTypeShow,
			Path: "/data/Firefly", SizeBytes: 2 * 1024 * 1024 * 1024,
			IntegrationID: 1, ExternalID: "s-firefly", Rating: 3,
		},
		{
			Title: "Firefly - Season 1", Type: integrations.MediaTypeSeason, ShowTitle: "Firefly", ShowExternalID: "s-firefly",
			Path: "/data/Firefly/S1", SizeBytes: 2 * 1024 * 1024 * 1024,
			IntegrationID: 1, ExternalID: "s-firefly-1", Rating: 3,
		},
		{
			Title: "Skip Me", Type: integrations.MediaTypeMovie,
			Path: "/data/Skip Me", SizeBytes: 2 * 1024 * 1024 * 1024,
			IntegrationID: 1, ExternalID: "m-skip", Rating: 3,
		},
		{
			Title: "The Avengers", Type: integrations.MediaTypeMovie,
			Path: "/data/The Avengers", SizeBytes: 1 * 1024 * 1024 * 1024,
			IntegrationID: 1, ExternalID: "m-avengers", Rating: 3,
			Collections: []string{"MCU"}, CollectionSources: map[string][]uint{"MCU": {1}},
		},
		{
			Title: "Iron Man", Type: integrations.MediaTypeMovie,
			Path: "/data/Iron Man", SizeBytes: 1 * 1024 * 1024 * 1024,
			IntegrationID: 1, ExternalID: "m-ironman", Rating: 3,
			Collections: []string{"MCU"}, CollectionSources: map[string][]uint{"MCU": {1}},
		},
	}
	o.EvaluateDiskGroup(
		NewRunAccumulator(), sunsetEscalateGroup(), onlyDisk(sunsetEscalateGroup()), items, registryWithDeleter(), 1,
		db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc, SunsetDays: 30},
		map[string]int{"file_size": 10}, nil,
		&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
	)

	live := map[string]bool{}
	for _, title := range del.titles {
		live[title] = true
	}
	if live["Firefly"] {
		t.Error("show-level Firefly should be deduped when seasons exist")
	}
	if live["Skip Me"] {
		t.Error("snoozed Skip Me should not be live-admitted")
	}
	if live["HeldA"] || live["HeldB"] {
		t.Errorf("already-held titles must not be live-admitted, got %v", del.titles)
	}
	if !live["Firefly - Season 1"] {
		t.Errorf("season should be live-admitted, got %v", del.titles)
	}
	if !live["The Avengers"] || !live["Iron Man"] {
		t.Errorf("collection expand should live-admit both MCU members, got %v", del.titles)
	}
}

// A critically full disk has a hold budget and an action budget. Only the action budget
// counts for the report, or a run would report two different numbers.
func TestEvaluateDiskGroup_SunsetEscalateReportsMissingSpaceOnce(t *testing.T) {
	bus := &stubPublisher{}
	o := New(Deps{
		Approval: &snoozeApproval{keys: map[string]bool{db.ItemKey(1, "m-1"): true}},
		Deletion: &capturingDeletion{}, Integrations: &stubIntegrations{}, Bus: bus,
		Sunset: &capturingSunset{release: services.SunsetRelease{Freed: 4 << 30, Queued: 1}},
	})
	o.EvaluateDiskGroup(
		NewRunAccumulator(), sunsetEscalateGroup(), onlyDisk(sunsetEscalateGroup()),
		[]integrations.MediaItem{sizedMovie("Serenity", "m-1", 12), sizedMovie("Serenity 2", "m-2", 4)}, registryWithDeleter(), 1,
		db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc, SunsetDays: 30}, map[string]int{"file_size": 10}, nil,
		&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
	)
	var got []events.TargetNotReachedEvent
	for _, event := range bus.events {
		if e, ok := event.(events.TargetNotReachedEvent); ok {
			got = append(got, e)
		}
	}
	// 15 GiB must go. Serenity is snoozed and Serenity 2 was released from its countdown.
	if len(got) != 1 || got[0].MissingBytes != 11<<30 || got[0].Skipped != 1 {
		t.Errorf("reported %+v, want 11 GiB missing and 1 item skipped", got)
	}
}

// An item on the countdown that could not be queued is tried again by the next run, so
// step 3 must not delete something else for it.
func TestEvaluateDiskGroup_SunsetEscalateStep3_DoesNotReplaceFailedHolds(t *testing.T) {
	for _, tt := range []struct {
		name    string
		release services.SunsetRelease
		live    []string
		missing int64 // Of the 15 GiB that must go
		failed  int
	}{
		{"enough waits", services.SunsetRelease{FailedBytes: 20 << 30, Failed: 2}, nil, 15 << 30, 2},
		{"more is needed", services.SunsetRelease{Freed: 4 << 30, Queued: 1, FailedBytes: 4 << 30, Failed: 1}, []string{"Serenity"}, 0, 0},
		{"too little is left", services.SunsetRelease{FailedBytes: 1 << 30, Failed: 1}, []string{"Serenity", "Serenity 2"}, 1 << 30, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bus, deletions := &stubPublisher{}, &capturingDeletion{}
			o := New(Deps{
				Approval: &stubApproval{}, Deletion: deletions, Integrations: &stubIntegrations{}, Bus: bus,
				Sunset: &capturingSunset{release: tt.release, held: map[string]bool{db.ItemKey(1, "held"): true}},
			})
			o.EvaluateDiskGroup(
				NewRunAccumulator(), sunsetEscalateGroup(), onlyDisk(sunsetEscalateGroup()),
				[]integrations.MediaItem{sizedMovie("Held", "held", 20), sizedMovie("Serenity", "m-1", 11), sizedMovie("Serenity 2", "m-2", 3)},
				registryWithDeleter(), 1,
				db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc, SunsetDays: 30}, map[string]int{"file_size": 10}, nil,
				&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
			)
			if !slices.Equal(deletions.titles, tt.live) {
				t.Errorf("deleted %q in addition, want %q", deletions.titles, tt.live)
			}
			var got events.TargetNotReachedEvent
			for _, event := range bus.events {
				if e, ok := event.(events.TargetNotReachedEvent); ok {
					got = e
				}
			}
			if got.MissingBytes != tt.missing || got.Failed != tt.failed {
				t.Errorf("reported %+v, want %d bytes missing and %d failed", got, tt.missing, tt.failed)
			}
		})
	}
}

// An app that did not list an item may have lost it, or could not be asked properly. Only
// in the second case, the item still counts.
func TestEvaluateDiskGroup_SunsetCountsUnloadedHolds(t *testing.T) {
	for _, tt := range []struct {
		name     string
		held     string
		unloaded map[uint]bool
		want     []string
	}{
		{"loaded completely", "not-listed", nil, []string{"Serenity"}},
		{"another app is incomplete", "not-listed", map[uint]bool{2: true}, []string{"Serenity"}},
		{"the app is incomplete", "not-listed", map[uint]bool{1: true}, nil},
		{"the app is incomplete, but has the item", "m-2", map[uint]bool{1: true}, []string{"Serenity"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			group := sunsetEscalateGroup()
			group.UsedBytes, group.ThresholdPct = 80<<30, 95 // 10 GiB must go, and it is not critical
			sunset := &capturingSunset{held: map[string]bool{db.ItemKey(1, tt.held): true}, heldSize: 10 << 30}
			o := New(Deps{Approval: &stubApproval{}, Deletion: &capturingDeletion{}, Integrations: &stubIntegrations{}, Sunset: sunset, Bus: &stubPublisher{}})
			disks := onlyDisk(group)
			disks.Unloaded = tt.unloaded
			o.EvaluateDiskGroup(
				NewRunAccumulator(), group, disks,
				[]integrations.MediaItem{sizedMovie("Serenity", "m-1", 12), sizedMovie("Serenity 2", "m-2", 4)}, registryWithDeleter(), 1,
				db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc, SunsetDays: 30}, map[string]int{"file_size": 10}, nil,
				&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
			)
			if !slices.Equal(sunset.titles, tt.want) {
				t.Errorf("put %q on the countdown, want %q", sunset.titles, tt.want)
			}
		})
	}
}

// Step 3 deletes without a countdown, because the disk is critically full. That does not
// justify deleting from another disk, even if it is in sunset mode too.
func TestEvaluateDiskGroup_SunsetEscalateStep3_OnlyOnItsOwnDisk(t *testing.T) {
	del := &capturingDeletion{}
	o := New(Deps{
		Approval:     &stubApproval{},
		Deletion:     del,
		Integrations: &stubIntegrations{collectionDeletion: true},
		Sunset: &capturingSunset{held: map[string]bool{
			db.ItemKey(1, "held-a"): true,
			db.ItemKey(1, "held-b"): true,
		}},
		Bus: &stubPublisher{},
	})
	member := func(title, externalID, path string) integrations.MediaItem {
		item := sizedMovie(title, externalID, 2)
		item.Path = path
		item.Collections, item.CollectionSources = []string{"Serenity Collection"}, map[string][]uint{"Serenity Collection": {1}}
		return item
	}
	items := []integrations.MediaItem{
		sizedMovie("HeldA", "held-a", 12),
		sizedMovie("HeldB", "held-b", 12),
		member("Serenity", "m-1", "/data/Serenity"),
		member("Serenity 2", "m-2", "/other/Serenity 2"),
		sizedMovie("Serenity Rising", "m-3", 1),
	}
	group := sunsetEscalateGroup()
	other := group
	other.ID, other.MountPath, other.UsedBytes = 2, "/other", 0
	disks := Disks{
		Layout: db.DiskLayout{Disks: []db.DiskID{group.DiskID(), other.DiskID()}},
		Groups: []db.DiskGroup{group, other},
	}
	o.EvaluateDiskGroup(
		NewRunAccumulator(), group, disks, items, registryWithDeleter(), 1,
		db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc, SunsetDays: 30},
		map[string]int{"file_size": 10}, nil,
		&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
	)
	if !slices.Equal(del.titles, []string{"Serenity Rising"}) {
		t.Errorf("deleted %v, want only the movie outside the collection", del.titles)
	}
}

// If both disks of a collection are full, the collection comes up twice in one run.
func TestEvaluateDiskGroup_HandsOnACollectionOnTwoDisksOnce(t *testing.T) {
	del := &capturingDeletion{}
	o := New(Deps{
		Approval: &stubApproval{}, Deletion: del, Bus: &stubPublisher{},
		Integrations: &stubIntegrations{collectionDeletion: true},
	})
	const gib int64 = 1024 * 1024 * 1024
	mounts := []string{"/data", "/other"}
	var disks Disks
	items := make([]integrations.MediaItem, 0, len(mounts))
	for i, mount := range mounts {
		group := db.DiskGroup{
			ID: uint(i + 1), DiskNumber: 1, MountPath: mount, Mode: db.ModeDryRun,
			TotalBytes: 10 * gib, UsedBytes: 9 * gib, ThresholdPct: 80, TargetPct: 20,
		}
		disks.Groups = append(disks.Groups, group)
		disks.Layout.Disks = append(disks.Layout.Disks, group.DiskID())
		item := twoGBItem("Serenity " + mount)
		item.Path = mount + "/Serenity"
		item.Collections, item.CollectionSources = []string{"Serenity Collection"}, map[string][]uint{"Serenity Collection": {1}}
		items = append(items, item)
	}

	acc, queued := NewRunAccumulator(), 0
	for _, group := range disks.Groups {
		queued += o.EvaluateDiskGroup(
			acc, group, disks, items, integrations.NewIntegrationRegistry(), 1,
			db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc}, map[string]int{"file_size": 10}, nil,
			&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
		)
	}
	if queued != 2 || len(del.titles) != 2 {
		t.Errorf("queued %d items: %v, want each movie once", queued, del.titles)
	}
}

// Snoozing one item must not protect another item that shares its title.
func TestFilterCandidates_SnoozeMatchesIdentityNotTitle(t *testing.T) {
	item := func(integrationID uint, externalID string) engine.EvaluatedItem {
		return engine.EvaluatedItem{Score: 1, Item: integrations.MediaItem{
			Title: "Serenity", Type: integrations.MediaTypeMovie, IntegrationID: integrationID, ExternalID: externalID,
		}}
	}
	filtered, stats := filterCandidates(
		[]engine.EvaluatedItem{item(1, "1"), item(1, "2"), item(2, "1")},
		map[string]bool{db.ItemKey(1, "1"): true},
	)
	if stats.snoozed != 1 || len(filtered) != 2 {
		t.Fatalf("snoozed=%d kept=%d, want 1 and 2", stats.snoozed, len(filtered))
	}
	for _, ev := range filtered {
		if ev.Item.IntegrationID == 1 && ev.Item.ExternalID == "1" {
			t.Error("the snoozed item was kept as a candidate")
		}
	}
}

// A failed escalation must not fall through to step 3, which deletes items that
// were never on hold.
func TestEvaluateDiskGroup_FailedEscalationDeletesNothing(t *testing.T) {
	del := &capturingDeletion{}
	bus := &stubPublisher{}
	o := New(Deps{
		Approval:     &stubApproval{},
		Deletion:     del,
		Integrations: &stubIntegrations{},
		Sunset:       &capturingSunset{escalateErr: errors.New("database error")},
		Bus:          bus,
	})
	items := []integrations.MediaItem{sizedMovie("Serenity", "1", 12), sizedMovie("Serenity 2", "2", 12)}

	o.EvaluateDiskGroup(
		NewRunAccumulator(), sunsetEscalateGroup(), onlyDisk(sunsetEscalateGroup()), items, registryWithDeleter(), 1,
		db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc, SunsetDays: 30},
		map[string]int{"file_size": 10}, nil,
		&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
	)

	if len(del.titles) != 0 {
		t.Errorf("deleted %v after a failed escalation", del.titles)
	}
	for _, ev := range bus.events {
		if _, ok := ev.(events.EngineErrorEvent); ok {
			return
		}
	}
	t.Error("the failure was not published")
}

type failingIntegrations struct{}

func (failingIntegrations) GetByID(uint) (*db.IntegrationConfig, error) {
	return nil, errors.New("database error")
}

// Without its settings, an item could be deleted apart from a protected
// collection, or without the import exclusion the user chose.
func TestEvaluateDiskGroup_UnknownIntegrationSettingsDeleteNothing(t *testing.T) {
	for _, collections := range [][]string{nil, {"Firefly Collection"}} {
		del := &capturingDeletion{}
		o := New(Deps{
			Approval:     &stubApproval{},
			Deletion:     del,
			Integrations: failingIntegrations{},
			Bus:          &stubPublisher{},
		})
		group := sunsetEscalateGroup()
		group.Mode = db.ModeAuto
		item := sizedMovie("Serenity", "1", 12)
		item.Collections = collections

		o.EvaluateDiskGroup(
			NewRunAccumulator(), group, onlyDisk(group), []integrations.MediaItem{item}, registryWithDeleter(), 1,
			db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc},
			map[string]int{"file_size": 10}, nil,
			&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
		)
		if len(del.titles) != 0 {
			t.Errorf("collections %v: deleted %v without its settings", collections, del.titles)
		}
	}
}

// tvItems returns a 10 GB show and its two seasons, as the Sonarr client does.
func tvItems(showID string, integrationID uint) []integrations.MediaItem {
	item := func(kind integrations.MediaType, id, title string, gb int64) integrations.MediaItem {
		return integrations.MediaItem{
			Type: kind, ExternalID: id, IntegrationID: integrationID, Title: title,
			Path: "/data/" + showID, SizeBytes: gb << 30,
		}
	}
	items := []integrations.MediaItem{
		item(integrations.MediaTypeShow, showID, "Firefly", 10),
		item(integrations.MediaTypeSeason, showID+"-s1", "Firefly - Season 1", 6),
		item(integrations.MediaTypeSeason, showID+"-s2", "Firefly - Season 2", 4),
	}
	for i := range items[1:] {
		items[i+1].ShowTitle = "Firefly"
		items[i+1].ShowExternalID = showID
	}
	return items
}

// A show scores higher than its seasons when size counts, so it used to be deleted
// if its seasons were not needed to free enough space (#174).
func TestEvaluateDiskGroup_DeletesSeasonsNotTheirShow(t *testing.T) {
	integrationID := uint(1)
	otherShow := tvItems("2", integrationID)[:1] // Same title, but it has no seasons
	collection := tvItems("1", 1)
	for i := range collection {
		collection[i].Collections = []string{"Firefly Collection"}
		collection[i].SetIntegration(1)
	}

	for _, tt := range []struct {
		name       string
		items      []integrations.MediaItem
		rules      []db.CustomRule
		collection bool
		want       []string
	}{
		{name: "season is enough", items: tvItems("1", 1), want: []string{"1-s1"}},
		{
			name:  "protected seasons protect the show",
			items: tvItems("1", 1),
			rules: []db.CustomRule{{IntegrationID: &integrationID, Field: "type", Operator: "==", Value: "season", Effect: "always_keep", Enabled: true}},
		},
		{name: "show without seasons", items: append(tvItems("1", 1), otherShow...), want: []string{"2"}},
		{name: "collection", items: collection, collection: true, want: []string{"1-s1", "1-s2"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			del := &capturingDeletion{}
			o := New(Deps{
				Approval:     &stubApproval{},
				Deletion:     del,
				Integrations: &stubIntegrations{collectionDeletion: tt.collection},
				Bus:          &stubPublisher{},
			})
			// 5 GB over the target, which the first season alone covers.
			group := db.DiskGroup{
				ID: 1, Mode: db.ModeAuto, DiskNumber: 1, MountPath: "/data",
				TotalBytes: 100 << 30, UsedBytes: 90 << 30, ThresholdPct: 86, TargetPct: 85,
			}
			o.EvaluateDiskGroup(
				NewRunAccumulator(), group, onlyDisk(group), tt.items, registryWithDeleter(), 1,
				db.PreferenceSet{TiebreakerMethod: db.TiebreakerSizeDesc},
				map[string]int{"file_size": 10}, tt.rules,
				&engine.EvaluationContext{ActiveIntegrationTypes: map[integrations.IntegrationType]bool{}},
			)
			got := make([]string, 0, len(del.reqs))
			for _, req := range del.reqs {
				got = append(got, req.Item.ExternalID)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("deleted %v, want %v", got, tt.want)
			}
		})
	}
}

// onlyDisk is a run in which the group is the only disk.
func onlyDisk(group db.DiskGroup) Disks {
	return Disks{Layout: db.DiskLayout{Disks: []db.DiskID{group.DiskID()}}, Groups: []db.DiskGroup{group}}
}
