package integrations

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestEnrichmentPipeline_ReportsWhatIsMissing(t *testing.T) {
	down := errors.New("no answer")
	pipeline := NewEnrichmentPipeline()
	pipeline.AddFrom(1, NewRequestEnricher(&mockRequestProvider{err: down}))
	pipeline.AddFrom(2, NewRequestEnricher(&mockRequestProvider{}))
	pipeline.AddFrom(3, NewBulkWatchEnricher("Plays", 20, &mockWatchDataProvider{err: down}))
	stats := pipeline.Run([]MediaItem{{Title: "Serenity"}})

	want := []MissingData{{3, EnrichCapWatchData}, {3, EnrichCapAddedDates}, {1, EnrichCapRequestData}}
	if !slices.Equal(stats.Missing, want) {
		t.Errorf("missing = %v, want %v", stats.Missing, want)
	}
	// Another service still provides requests, so they keep counting for the score.
	if slices.Contains(stats.FailedCapabilities, EnrichCapRequestData) || !slices.Contains(stats.FailedCapabilities, EnrichCapWatchData) {
		t.Errorf("failed capabilities = %v, want the plays but not the requests", stats.FailedCapabilities)
	}
}

// Jellystat only knows the IDs of Jellyfin. Without a way to translate them, its plays
// cannot be used, although Jellystat itself works.
func TestBuildFullPipeline_JellystatNeedsTheIDsOfJellyfin(t *testing.T) {
	jellyfin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer jellyfin.Close()

	for _, withJellystat := range []bool{true, false} {
		registry := NewIntegrationRegistry()
		registry.Register(1, NewJellyfinClient(jellyfin.URL, "key"))
		if withJellystat {
			registry.Register(2, NewJellystatClient(jellyfin.URL, "key"))
		}
		missing := BuildFullPipeline(registry).missing
		if want := (MissingData{1, EnrichCapWatchData}); slices.Contains(missing, want) != withJellystat {
			t.Errorf("missing = %v with Jellystat: %v", missing, withJellystat)
		}
	}
}
