package backup

import (
	"errors"
	"fmt"
	"testing"

	"gorm.io/gorm"

	"capacitarr/internal/db"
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

func seedIntegration(t *testing.T, database *gorm.DB) uint {
	t.Helper()
	ic := db.IntegrationConfig{
		Type:   "sonarr",
		Name:   "Test Sonarr",
		URL:    "http://localhost:8989",
		APIKey: "test-key",
	}
	if err := database.Create(&ic).Error; err != nil {
		t.Fatalf("Failed to seed integration: %v", err)
	}
	return ic.ID
}

// testDiskGroups implements diskGroupStore for backups without disk choices.
type testDiskGroups struct {
	db *gorm.DB
}

func newTestDiskGroups(database *gorm.DB) *testDiskGroups {
	return &testDiskGroups{db: database}
}

func (s *testDiskGroups) List() ([]db.DiskGroup, error) {
	groups := make([]db.DiskGroup, 0)
	if err := s.db.Find(&groups).Error; err != nil {
		return nil, fmt.Errorf("failed to fetch disk groups: %w", err)
	}
	return groups, nil
}

// The tests of these are in the services package, with the real service.
func (s *testDiskGroups) RestoreDisks(*gorm.DB, string, map[uint]int) (func(), error) {
	return nil, errors.New("not supported here")
}

func (s *testDiskGroups) AskForDisks(*gorm.DB, string) (func(), error) {
	return nil, errors.New("not supported here")
}
