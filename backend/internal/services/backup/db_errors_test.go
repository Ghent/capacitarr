package backup

import (
	"errors"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/db/dbtest"
)

// A rule whose integration cannot be looked up must stop a sync import. If it
// were skipped as unmatched, sync would also delete the stored rule.
func TestImport_FailedIntegrationLookupKeepsRules(t *testing.T) {
	imports := map[string]func(*BackupService, SettingsExportEnvelope, ImportSections) error{
		"import": func(s *BackupService, e SettingsExportEnvelope, sec ImportSections) error {
			_, err := s.Import(e, sec)
			return err
		},
		"commit": func(s *BackupService, e SettingsExportEnvelope, sec ImportSections) error {
			_, err := s.CommitImport(e, sec, nil)
			return err
		},
	}
	for name, run := range imports {
		t.Run(name, func(t *testing.T) {
			database := setupTestDB(t)
			integrationID := seedIntegration(t, database)
			svc := NewBackupService(database, newTestBus(t))
			if err := database.Create(&db.CustomRule{
				IntegrationID: &integrationID, Field: "title", Operator: "==", Value: "Firefly", Effect: "always_keep", Enabled: true,
			}).Error; err != nil {
				t.Fatalf("Failed to seed rule: %v", err)
			}
			envelope, err := svc.Export(ExportSections{Rules: true}, "test")
			if err != nil {
				t.Fatalf("Export: %v", err)
			}

			// The pre-import snapshot reads the integrations once.
			restore := dbtest.Fail(t, database, dbtest.Read, "integration_configs", 1)
			err = run(svc, *envelope, ImportSections{Rules: true, Mode: ImportModeSync})
			restore()
			if !errors.Is(err, dbtest.ErrInjected) {
				t.Errorf("error = %v, want the database error", err)
			}
			var count int64
			if err := database.Model(&db.CustomRule{}).Count(&count).Error; err != nil || count != 1 {
				t.Errorf("rules = %d, err = %v; want the protective rule kept", count, err)
			}
		})
	}
}

func TestImport_FailedWritesAndLookupsAreErrors(t *testing.T) {
	all := ExportSections{Preferences: true, Integrations: true, NotificationChannels: true}
	tests := []struct {
		name, table string
		op          dbtest.Op
		sections    ImportSections
	}{
		{"weights", "scoring_factor_weights", dbtest.Update, ImportSections{Preferences: true}},
		{"integrations", "integration_configs", dbtest.Read, ImportSections{Integrations: true}},
		{"notifications", "notification_configs", dbtest.Read, ImportSections{NotificationChannels: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			database := setupTestDB(t)
			seedIntegration(t, database)
			for _, row := range []any{
				&db.ScoringFactorWeight{FactorKey: "file_size", Weight: 5},
				&db.NotificationConfig{Type: "discord", Name: "Discord", WebhookURL: "http://localhost"},
			} {
				if err := database.Create(row).Error; err != nil {
					t.Fatalf("Failed to seed: %v", err)
				}
			}
			svc := NewBackupService(database, newTestBus(t))
			envelope, err := svc.Export(all, "test")
			if err != nil {
				t.Fatalf("Export: %v", err)
			}
			dbtest.Fail(t, database, tt.op, tt.table, 0)
			if _, err := svc.Import(*envelope, tt.sections); !errors.Is(err, dbtest.ErrInjected) {
				t.Errorf("Import error = %v, want the database error", err)
			}
		})
	}
}

func TestExportAndPreview_FailedReadsAreErrors(t *testing.T) {
	sections := ImportSections{Preferences: true, Rules: true, NotificationChannels: true, DiskGroups: true, Mode: ImportModeSync}
	envelope := SettingsExportEnvelope{
		Version:              1,
		Preferences:          &PreferencesExport{},
		Rules:                []RuleExport{{Field: "title", Operator: "==", Value: "Firefly", Effect: "always_keep"}},
		NotificationChannels: []NotificationExport{{Name: "Discord", Type: "discord"}},
		DiskGroups:           []DiskGroupExport{{MountPath: "/data"}},
	}
	for _, table := range []string{"preference_sets", "custom_rules", "notification_configs", "disk_groups"} {
		t.Run(table, func(t *testing.T) {
			database := setupTestDB(t)
			svc := NewBackupService(database, newTestBus(t))
			svc.SetDiskGroupService(newTestDiskGroups(database))
			dbtest.Fail(t, database, dbtest.Read, table, 0)
			if _, err := svc.PreviewImport(envelope, sections); !errors.Is(err, dbtest.ErrInjected) {
				t.Errorf("PreviewImport error = %v, want the database error", err)
			}
		})
	}
	t.Run("export weights", func(t *testing.T) {
		database := setupTestDB(t)
		dbtest.Fail(t, database, dbtest.Read, "scoring_factor_weights", 0)
		if _, err := NewBackupService(database, newTestBus(t)).Export(ExportSections{Preferences: true}, "test"); !errors.Is(err, dbtest.ErrInjected) {
			t.Errorf("Export error = %v, want the database error", err)
		}
	})
}
