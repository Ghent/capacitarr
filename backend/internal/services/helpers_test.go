package services

import (
	"testing"

	"gorm.io/gorm"

	"capacitarr/internal/db"
	"capacitarr/internal/db/dbtest"
	"capacitarr/internal/events"
)

// setupTestDB returns a database like that of a new install.
func setupTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	return dbtest.New(t)
}

// seedTestIntegration creates a test integration and returns a pointer to its ID.
func seedTestIntegration(t *testing.T, database *gorm.DB) *uint {
	t.Helper()
	ic := db.IntegrationConfig{
		Name:    "my-sonarr",
		Type:    "sonarr",
		URL:     "http://localhost:8989",
		APIKey:  "test-api-key",
		Enabled: true,
	}
	if err := database.Create(&ic).Error; err != nil {
		t.Fatalf("Failed to seed test integration: %v", err)
	}
	return &ic.ID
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

func seedDiskGroup(t *testing.T, database *gorm.DB) uint {
	t.Helper()
	dg := db.DiskGroup{
		MountPath:    "/mnt/media",
		TotalBytes:   1000000000,
		UsedBytes:    900000000,
		ThresholdPct: 80.0,
		TargetPct:    70.0,
	}
	if err := database.Create(&dg).Error; err != nil {
		t.Fatalf("Failed to seed disk group: %v", err)
	}
	return dg.ID
}
