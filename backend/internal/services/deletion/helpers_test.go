package deletion

import (
	"fmt"
	"testing"
	"time"

	_ "github.com/ncruces/go-sqlite3/embed"
	"github.com/ncruces/go-sqlite3/gormlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"capacitarr/internal/db"
	"capacitarr/internal/events"
)

// setupTestDB creates an in-memory SQLite database with migrations applied.
// Local helper — testutil pulls in routes → services and would cycle.
func setupTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	database, err := gorm.Open(gormlite.Open(":memory:"), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		t.Fatalf("Failed to open in-memory SQLite: %v", err)
	}

	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("Failed to get underlying sql.DB: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)

	if err := db.RunMigrations(sqlDB); err != nil {
		t.Fatalf("Failed to run migrations: %v", err)
	}

	pref := db.PreferenceSet{ID: 1, DefaultDiskGroupMode: db.ModeDryRun, LogLevel: db.LogLevelInfo, AuditLogRetentionDays: 30}
	if err := database.FirstOrCreate(&pref, db.PreferenceSet{ID: 1}).Error; err != nil {
		t.Fatalf("Failed to seed preferences: %v", err)
	}

	return database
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

func seedPendingItem(t *testing.T, database *gorm.DB, integrationID uint) db.ApprovalQueueItem {
	t.Helper()
	item := db.ApprovalQueueItem{
		MediaName:     "Firefly",
		MediaType:     "show",
		SizeBytes:     5069636198,
		Score:         0.85,
		IntegrationID: integrationID,
		ExternalID:    "1",
		Status:        db.StatusPending,
	}
	if err := database.Create(&item).Error; err != nil {
		t.Fatalf("Failed to seed approval queue item: %v", err)
	}
	return item
}

// AuditLogService is a test-only GORM auditor so deletion tests keep calling
// NewAuditLogService without importing the parent services package (cycle).
// Method bodies match services.AuditLogService for the deletionAuditor surface.
type AuditLogService struct {
	db *gorm.DB
}

func NewAuditLogService(database *gorm.DB) *AuditLogService {
	return &AuditLogService{db: database}
}

func (s *AuditLogService) Create(entry db.AuditLogEntry) error {
	entry.CreatedAt = time.Now().UTC()
	if err := s.save(&entry); err != nil {
		return fmt.Errorf("failed to create audit log entry: %w", err)
	}
	return nil
}

func (s *AuditLogService) save(entry *db.AuditLogEntry) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if entry.IntegrationID != nil {
			var apps int64
			if err := tx.Model(&db.IntegrationConfig{}).Where("id = ?", *entry.IntegrationID).Count(&apps).Error; err != nil {
				return err
			}
			if apps == 0 {
				entry.IntegrationID = nil
			}
		}
		return tx.Create(entry).Error
	})
}

func (s *AuditLogService) LogSent(entry db.AuditLogEntry) (uint, error) {
	entry.Action = db.ActionPendingDelete
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		entry.CreatedAt = time.Now().UTC()
		err = s.save(&entry)
		if err == nil {
			return entry.ID, nil
		}
		entry.ID = 0
	}
	return 0, fmt.Errorf("failed to create pending delete audit after 3 attempts: %w", err)
}

func (s *AuditLogService) LogDeleted(id uint) error { return s.logResult(id, db.ActionDeleted) }

func (s *AuditLogService) LogFailed(id uint) error { return s.logResult(id, db.ActionFailed) }

func (s *AuditLogService) logResult(id uint, action string) error {
	var entry db.AuditLogEntry
	if err := s.db.First(&entry, id).Error; err != nil {
		return err
	}
	entry.ID, entry.Action = 0, action
	return s.Create(entry)
}

// noProtection is a ProtectionChecker without rules.
type noProtection struct{}

func (noProtection) FindProtection(uint, string, string) (*Protection, error) { return nil, nil }
