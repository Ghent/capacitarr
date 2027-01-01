package poller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
	"capacitarr/internal/services"
)

// fakePlex has the label "Keep" on every movie of the lab. Like the real one, it names
// labels only when asked for the labels of a library (#254).
type fakePlex struct {
	broken atomic.Value // Requests with this text in their URI fail
}

func (f *fakePlex) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const movies = `{"MediaContainer":{"Metadata":[
		{"ratingKey":"1","type":"movie","title":"Serenity","Guid":[{"id":"tmdb://1001"}]},
		{"ratingKey":"2","type":"movie","title":"Serenity 2","Guid":[{"id":"tmdb://1002"}]},
		{"ratingKey":"3","type":"movie","title":"Serenity 3","Guid":[{"id":"tmdb://1003"}]},
		{"ratingKey":"4","type":"movie","title":"Serenity Rising","Guid":[{"id":"tmdb://1004"}]}]}}`
	answers := map[string]string{
		"/library/sections":            `{"MediaContainer":{"Directory":[{"key":"1","type":"movie","title":"Movies"}]}}`,
		"/library/sections/1/all":      movies,
		"/library/sections/1/label":    `{"MediaContainer":{"Directory":[{"key":"11","title":"Keep"}]}}`,
		"/library/onDeck":              `{"MediaContainer":{"size":0}}`,
		"/status/sessions/history/all": `{"MediaContainer":{"size":0,"totalSize":0}}`,
	}
	answer, ok := answers[r.URL.Path]
	if broken, _ := f.broken.Load().(string); !ok || broken != "" && strings.Contains(r.URL.RequestURI(), broken) {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(json.RawMessage(answer))
}

// labelRules protect every movie with a label of fakePlex.
var labelRules = map[string]db.CustomRule{
	"label":                {Field: "label", Operator: "==", Value: "Keep"},
	"deprecated has label": {Field: "haslabel", Operator: "==", Value: "true"},
}

func addPlex(t *testing.T, reg *services.Registry) *fakePlex {
	t.Helper()
	fake := &fakePlex{}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	addService(t, reg, "plex", integrations.NewPlexClient(server.URL, "key"))
	return fake
}

func TestLab_PlexLabelsProtectMedia(t *testing.T) {
	for name, rule := range labelRules {
		t.Run(name, func(t *testing.T) {
			p, reg, lab := setupLab(t, "shared-disk", db.ModeAuto)
			addPlex(t, reg)
			addMovieRule(t, reg, rule.Field, rule.Operator, rule.Value, "always_keep")
			p.poll()
			settle(t, reg)
			if theGroup(t, reg).Paused() {
				t.Error("the cleanup is paused although Plex works")
			}
			if apps := deletedThrough(lab); apps["radarr"] || !apps["sonarr"] {
				t.Errorf("deleted through %v, want only sonarr, because the movies are protected", apps)
			}
		})
	}
}

func TestLab_MissingPlexLabelsPauseTheCleanup(t *testing.T) {
	for request, broken := range map[string]string{"the labels": "/label?", "the items with a label": "label=11"} {
		for name, rule := range labelRules {
			for _, mode := range []string{db.ModeAuto, db.ModeSunset, db.ModeApproval} {
				t.Run(request+"/"+name+"/"+mode, func(t *testing.T) {
					p, reg, lab := setupLab(t, "shared-disk", mode)
					addPlex(t, reg).broken.Store(broken)
					addMovieRule(t, reg, rule.Field, rule.Operator, rule.Value, "always_keep")
					if mode == db.ModeSunset {
						holdExpiredMovie(t, reg, setUpSunset(t, p, reg).ID, 1)
					}
					wantPaused(t, p, reg, lab)
					missing := theGroup(t, reg).MissingData
					if len(missing) != 1 || missing[0].Kind != integrations.EnrichCapLabels {
						t.Errorf("missing data = %+v, want only the labels", missing)
					}
				})
			}
		}
	}
}
