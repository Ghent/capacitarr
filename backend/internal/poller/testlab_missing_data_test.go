package poller

import (
	"cmp"
	"errors"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
	"capacitarr/internal/services"
	"capacitarr/internal/services/approval"
	"capacitarr/internal/testlab"
)

// These tests cover services that fail although a rule or a collection needs their data
// to protect media (#200). The lab's movies have the TMDb IDs 1001 to 1004.

var errNoAnswer = errors.New("no answer")

// fakeSeerr has a request for every movie of the lab.
type fakeSeerr struct {
	offline  bool // Nothing works
	listDown bool // Only the list of requests fails, so the connection test passes
}

func (s *fakeSeerr) TestConnection() error {
	if s.offline {
		return errNoAnswer
	}
	return nil
}

func (s *fakeSeerr) GetRequestedMedia() ([]integrations.MediaRequest, error) {
	if s.offline || s.listDown {
		return nil, errNoAnswer
	}
	var requests []integrations.MediaRequest
	for id := 1001; id <= 1004; id++ {
		requests = append(requests, integrations.MediaRequest{Key: integrations.NewTMDbKey(integrations.MediaTypeMovie, id), RequestedBy: "mal"})
	}
	return requests, nil
}

// fakeMediaServer has one collection with the given items.
type fakeMediaServer struct {
	name       string // The default is "Favorites"
	collection []integrations.TMDbKey
	down       bool
}

func (s *fakeMediaServer) TestConnection() error { return nil }

func (s *fakeMediaServer) GetCollectionMemberships() (map[integrations.TMDbKey][]string, error) {
	if s.down {
		return nil, errNoAnswer
	}
	memberships := map[integrations.TMDbKey][]string{}
	for _, key := range s.collection {
		memberships[key] = []string{cmp.Or(s.name, "Favorites")}
	}
	return memberships, nil
}

func addService(t *testing.T, reg *services.Registry, kind string, client any) db.IntegrationConfig {
	t.Helper()
	config, err := reg.Integration.Create(db.IntegrationConfig{
		Type: kind, Name: kind, URL: "http://" + kind + ".invalid", APIKey: testlab.APIKey, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	reg.Integration.SetTestClient(config.ID, client)
	return *config
}

// addMovieRule adds a rule for the movies.
func addMovieRule(t *testing.T, reg *services.Registry, field, operator, value, effect string) {
	t.Helper()
	id := integrationNamed(t, reg, "radarr").ID
	if _, err := reg.Rules.Create(db.CustomRule{
		IntegrationID: &id, Field: field, Operator: operator, Value: value, Effect: effect, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
}

// keepRequestedMovies connects a Seerr with a request for every movie, and protects them.
func keepRequestedMovies(t *testing.T, reg *services.Registry) *fakeSeerr {
	t.Helper()
	seerr := &fakeSeerr{}
	addService(t, reg, "seerr", seerr)
	addMovieRule(t, reg, "requested", "==", "true", "always_keep")
	return seerr
}

// deletedThrough returns the apps that were asked to delete something.
func deletedThrough(lab *testlab.Lab) map[string]bool {
	apps := map[string]bool{}
	for _, r := range lab.Requests(testlab.Changes) {
		apps[r.Service] = true
	}
	return apps
}

func TestLab_MissingRequestsPauseTheCleanup(t *testing.T) {
	failures := map[string]fakeSeerr{
		"stopped":           {offline: true},
		"only the requests": {listDown: true},
	}
	for name, failure := range failures {
		t.Run(name, func(t *testing.T) {
			for _, mode := range []string{db.ModeAuto, db.ModeSunset, db.ModeApproval} {
				t.Run(mode, func(t *testing.T) {
					p, reg, lab := setupLab(t, "shared-disk", mode)
					*keepRequestedMovies(t, reg) = failure
					if mode == db.ModeSunset {
						holdExpiredMovie(t, reg, setUpSunset(t, p, reg).ID, 1)
					}
					wantPaused(t, p, reg, lab)
					items, err := reg.Approval.ListQueue(db.StatusPending, 100, nil)
					if err != nil || len(items) != 0 {
						t.Errorf("%d items proposed (error %v), want none", len(items), err)
					}
				})
			}
		})
	}
}

func TestLab_CleanupContinuesWithTheMissingData(t *testing.T) {
	p, reg, lab := setupLab(t, "shared-disk", db.ModeAuto)
	seerr := keepRequestedMovies(t, reg)
	seerr.offline = true
	wantPaused(t, p, reg, lab)

	seerr.offline = false
	p.poll()
	settle(t, reg)
	if theGroup(t, reg).Paused() {
		t.Error("still paused although Seerr works again")
	}
	if apps := deletedThrough(lab); apps["radarr"] || !apps["sonarr"] {
		t.Errorf("deleted through %v, want only sonarr, because the movies are protected", apps)
	}
}

// A service that no protection depends on must not hold back the cleanup.
func TestLab_DataThatNothingNeedsDoesNotPause(t *testing.T) {
	rules := map[string]func(t *testing.T, reg *services.Registry){
		"no rule": func(*testing.T, *services.Registry) {},
		"other data": func(t *testing.T, reg *services.Registry) {
			addMovieRule(t, reg, "title", "==", "Serenity", "always_keep")
		},
		"only the score": func(t *testing.T, reg *services.Registry) {
			addMovieRule(t, reg, "requested", "==", "true", "prefer_keep")
		},
		"disabled": func(t *testing.T, reg *services.Registry) {
			addMovieRule(t, reg, "requested", "==", "true", "always_keep")
			if err := reg.DB.Model(&db.CustomRule{}).Where("1 = 1").Update("enabled", false).Error; err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, addRules := range rules {
		t.Run(name, func(t *testing.T) {
			p, reg, lab := setupLab(t, "shared-disk", db.ModeAuto)
			addService(t, reg, "seerr", &fakeSeerr{offline: true})
			addRules(t, reg)
			p.poll()
			settle(t, reg)
			if theGroup(t, reg).Paused() || len(lab.Requests(testlab.Changes)) == 0 {
				t.Error("the cleanup was held back")
			}
		})
	}
}

// What the user approves is checked against the last complete data.
func TestLab_ApprovalsAreCheckedAgainstTheLastCompleteData(t *testing.T) {
	p, reg, lab := setupLab(t, "shared-disk", db.ModeApproval)
	seerr := &fakeSeerr{}
	addService(t, reg, "seerr", seerr)
	p.poll()
	items, err := reg.Approval.ListQueue(db.StatusPending, 100, nil)
	if err != nil || len(items) == 0 {
		t.Fatalf("%d items proposed (error %v), so this test proves nothing", len(items), err)
	}

	addMovieRule(t, reg, "requested", "==", "true", "always_keep")
	seerr.offline = true
	wantPaused(t, p, reg, lab)

	apps := map[uint]string{integrationNamed(t, reg, "radarr").ID: "radarr", integrationNamed(t, reg, "sonarr").ID: "sonarr"}
	approved := map[string]bool{}
	for _, item := range items {
		if _, err := reg.Approval.ExecuteApproval(item.ID, services.ExecuteApprovalDeps{Deletion: reg.Deletion}); err != nil {
			t.Fatal(err)
		}
		approved[apps[item.IntegrationID]] = true
	}
	if !approved["radarr"] || !approved["sonarr"] {
		t.Fatalf("approved items of %v, so this test proves nothing", approved)
	}
	settle(t, reg)
	if deleted := deletedThrough(lab); deleted["radarr"] || !deleted["sonarr"] {
		t.Errorf("deleted through %v, want only sonarr, because the movies are protected", deleted)
	}
}

// After a restart there is no complete data yet, so nobody knows what is protected.
func TestLab_NothingIsDeletedWithoutAnyCompleteData(t *testing.T) {
	for _, polled := range []bool{true, false} {
		p, reg, lab := setupLab(t, "shared-disk", db.ModeAuto)
		keepRequestedMovies(t, reg).offline = true
		if polled {
			p.poll()
		}
		result, err := reg.Deletion.QueueManual([]approval.ManualDeleteRequest{{
			MediaName: "Serenity Rising", MediaType: "movie", IntegrationID: integrationNamed(t, reg, "radarr").ID, ExternalID: "4",
		}}, reg.Approval)
		if err != nil || result.Queued != 1 {
			t.Fatalf("QueueManual = %+v, %v", result, err)
		}
		waitForEmptyQueue(t, reg)
		if changes := lab.Requests(testlab.Changes); len(changes) != 0 {
			t.Errorf("deleted a movie that may be protected (after a run: %v): %+v", polled, changes)
		}
	}
}

// setUpFavorites connects a media server whose collection has the last movie and the
// first show. A rule protects all movies, and so that show too. Only the other show may
// be deleted, which does not free enough space.
func setUpFavorites(t *testing.T, reg *services.Registry, collectionDeletion bool) *fakeMediaServer {
	t.Helper()
	server := &fakeMediaServer{collection: []integrations.TMDbKey{
		integrations.NewTMDbKey(integrations.MediaTypeMovie, 1004),
		integrations.NewTMDbKey(integrations.MediaTypeShow, 3001),
	}}
	config := addService(t, reg, "plex", server)
	if err := reg.DB.Model(&config).Update("collection_deletion", collectionDeletion).Error; err != nil {
		t.Fatal(err)
	}
	addMovieRule(t, reg, "title", "contains", "Serenity", "always_keep")
	return server
}

func TestLab_MissingCollectionsPauseTheCleanup(t *testing.T) {
	p, reg, lab := setupLab(t, "shared-disk", db.ModeAuto)
	setUpFavorites(t, reg, true).down = true
	wantPaused(t, p, reg, lab)
}

// The app that is offline may have a protected item in a collection.
func TestLab_MissingCollectionItemsPauseTheCleanup(t *testing.T) {
	p, reg, lab := setupLab(t, "shared-disk", db.ModeAuto)
	setUpFavorites(t, reg, true)
	lab.FailRequests(func(r testlab.Request) bool { return r.Service == "radarr" })
	wantPaused(t, p, reg, lab)

	lab.FailRequests(nil)
	reg.Health.ReportSuccess(integrationNamed(t, reg, "radarr").ID) // Or this run skips it too
	p.poll()
	settle(t, reg)
	if len(lab.Requests(testlab.Changes)) == 0 || !mediaIDs(t, reg, "sonarr")["1"] {
		t.Error("the rule does not protect the show, so this test proves nothing")
	}
}

func TestLab_CollectionsThatAreNotDeletedDoNotPause(t *testing.T) {
	p, reg, lab := setupLab(t, "shared-disk", db.ModeAuto)
	setUpFavorites(t, reg, false).down = true
	p.poll()
	settle(t, reg)
	if theGroup(t, reg).Paused() || len(lab.Requests(testlab.Changes)) == 0 {
		t.Error("the cleanup was held back")
	}
}
