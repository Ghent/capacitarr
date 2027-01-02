package settings

import (
	"testing"

	"gorm.io/gorm"

	"capacitarr/internal/db/dbtest"
	"capacitarr/internal/events"
)

func setupTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	return dbtest.New(t)
}

func newTestBus(t *testing.T) *events.EventBus {
	t.Helper()
	bus := events.NewEventBus()
	t.Cleanup(func() { bus.Close() })
	return bus
}
