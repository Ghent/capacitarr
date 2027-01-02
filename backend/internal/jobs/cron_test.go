package jobs

import (
	"testing"

	"capacitarr/internal/config"
	"capacitarr/internal/db/dbtest"
	"capacitarr/internal/events"
	"capacitarr/internal/services"
)

// setupCronTestDB creates an in-memory SQLite database with migrations applied,
// seeds default preferences, and returns a service registry suitable for cron tests.
func setupCronTestDB(t *testing.T) *services.Registry {
	t.Helper()

	database := dbtest.New(t)

	bus := events.NewEventBus()
	t.Cleanup(func() { bus.Close() })

	cfg := &config.Config{JWTSecret: "test"}
	reg := services.NewRegistry(database, bus, cfg)
	reg.InitVersion("v0.0.0-test")

	return reg
}

func TestStart_ReturnsValidScheduler(t *testing.T) {
	reg := setupCronTestDB(t)

	c := Start(reg)
	if c == nil {
		t.Fatal("Expected Start() to return a non-nil *cron.Cron")
	}
	t.Cleanup(func() { c.Stop() })
}

func TestStart_RegistersExpectedEntries(t *testing.T) {
	reg := setupCronTestDB(t)

	c := Start(reg)
	t.Cleanup(func() { c.Stop() })

	entries := c.Entries()
	// Expected: hourly rollup, daily rollup, weekly rollup, monthly prune,
	// engine stats prune, activity prune, audit log prune, database backup, sunset expiry
	if len(entries) != 9 {
		t.Errorf("Expected 9 cron entries, got %d", len(entries))
	}
}

func TestStart_StopCleanly(t *testing.T) {
	reg := setupCronTestDB(t)

	c := Start(reg)

	// Stopping should not panic
	c.Stop()
}

func TestWrapJob_RecoversPanic(_ *testing.T) {
	wrapped := wrapJob("test", func() {
		panic("boom")
	})
	wrapped() // must not panic
}
