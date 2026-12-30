package backup

import (
	"errors"
	"slices"
	"testing"

	"gorm.io/gorm"

	"capacitarr/internal/db"
	"capacitarr/internal/db/dbtest"
)

// importPaths are the two ways to run an import.
var importPaths = map[string]func(*BackupService, SettingsExportEnvelope, ImportSections) (*ImportResult, error){
	"import": func(s *BackupService, e SettingsExportEnvelope, sec ImportSections) (*ImportResult, error) {
		return s.Import(e, sec)
	},
	"commit": func(s *BackupService, e SettingsExportEnvelope, sec ImportSections) (*ImportResult, error) {
		return s.CommitImport(e, sec, nil)
	},
}

// seedSonarrAndRadarr creates two integrations with one rule each and returns a
// file that holds only Sonarr, so that a sync import removes Radarr.
func seedSonarrAndRadarr(t *testing.T, database *gorm.DB) SettingsExportEnvelope {
	t.Helper()
	for _, seed := range []struct{ kind, name, title string }{
		{"sonarr", "Firefly Sonarr", "Firefly"},
		{"radarr", "Serenity Radarr", "Serenity"},
	} {
		integration := db.IntegrationConfig{Type: seed.kind, Name: seed.name, URL: "http://localhost", APIKey: "test-key"}
		if err := database.Create(&integration).Error; err != nil {
			t.Fatalf("Failed to seed integration: %v", err)
		}
		if err := database.Create(&db.CustomRule{
			IntegrationID: &integration.ID, Field: "title", Operator: "==", Value: seed.title, Effect: "always_keep", Enabled: true,
		}).Error; err != nil {
			t.Fatalf("Failed to seed rule: %v", err)
		}
	}
	return SettingsExportEnvelope{
		Version:      1,
		Integrations: []IntegrationExport{{Name: "Firefly Sonarr", Type: "sonarr", URL: "http://localhost"}},
	}
}

func ruleValues(t *testing.T, database *gorm.DB) []string {
	t.Helper()
	var values []string
	if err := database.Model(&db.CustomRule{}).Order("id").Pluck("value", &values).Error; err != nil {
		t.Fatalf("Failed to read rules: %v", err)
	}
	return values
}

func TestImport_SyncStopsWhenBackupFails(t *testing.T) {
	for name, run := range importPaths {
		t.Run(name, func(t *testing.T) {
			database := setupTestDB(t)
			seedSonarrAndRadarr(t, database)
			svc := NewBackupService(database, newTestBus(t))
			sonarr, sonarrType := "Firefly Sonarr", "sonarr"
			envelope := SettingsExportEnvelope{Version: 1, Rules: []RuleExport{{
				Field: "title", Operator: "==", Value: "Firefly 2", Effect: "always_keep", Enabled: true,
				IntegrationName: &sonarr, IntegrationType: &sonarrType,
			}}}

			// Only the backup reads the rules this way, so without the backup
			// check the import would succeed and delete them.
			restore := dbtest.Fail(t, database, dbtest.Read, "custom_rules", 0)
			_, err := run(svc, envelope, ImportSections{Rules: true, Mode: ImportModeSync})
			restore()

			if !errors.Is(err, ErrSafetyBackup) || !errors.Is(err, dbtest.ErrInjected) {
				t.Errorf("error = %v, want ErrSafetyBackup wrapping the database error", err)
			}
			if got := ruleValues(t, database); !slices.Equal(got, []string{"Firefly", "Serenity"}) {
				t.Errorf("rules = %v, want them unchanged", got)
			}
		})
	}
}

func TestImport_MergeMakesNoBackup(t *testing.T) {
	for name, run := range importPaths {
		t.Run(name, func(t *testing.T) {
			database := setupTestDB(t)
			envelope := seedSonarrAndRadarr(t, database)
			result, err := run(NewBackupService(database, newTestBus(t)), envelope, ImportSections{Integrations: true, Mode: ImportModeMerge})
			if err != nil {
				t.Fatalf("import: %v", err)
			}
			if result.PreImportSnapshot != nil || result.ItemsDeleted != 0 {
				t.Errorf("backup = %v, deleted = %d; want neither", result.PreImportSnapshot, result.ItemsDeleted)
			}
		})
	}
}

// Removing an integration deletes its rules, even if Rules is not selected.
func TestImport_SyncBacksUpRulesOfRemovedIntegrations(t *testing.T) {
	for name, run := range importPaths {
		t.Run(name, func(t *testing.T) {
			database := setupTestDB(t)
			envelope := seedSonarrAndRadarr(t, database)
			svc := NewBackupService(database, newTestBus(t))

			result, err := run(svc, envelope, ImportSections{Integrations: true, Mode: ImportModeSync})
			if err != nil {
				t.Fatalf("import: %v", err)
			}
			if got := ruleValues(t, database); !slices.Equal(got, []string{"Firefly"}) {
				t.Fatalf("rules = %v, want only Firefly", got)
			}
			if result.ItemsDeleted != 2 {
				t.Errorf("ItemsDeleted = %d, want the integration and its rule", result.ItemsDeleted)
			}
			if result.PreImportSnapshot == nil || len(result.PreImportSnapshot.Rules) != 2 {
				t.Fatalf("backup = %+v, want both rules", result.PreImportSnapshot)
			}

			// Restoring the backup brings back every rule, once.
			if _, err := run(svc, *result.PreImportSnapshot, ImportSections{Integrations: true, Rules: true, Mode: ImportModeSync}); err != nil {
				t.Fatalf("restore: %v", err)
			}
			if got := ruleValues(t, database); !slices.Equal(got, []string{"Firefly", "Serenity"}) {
				t.Errorf("restored rules = %v, want Firefly and Serenity", got)
			}
		})
	}
}

func TestPreviewImport_ListsRulesOfRemovedIntegrations(t *testing.T) {
	const firefly, serenity = "title == Firefly", "title == Serenity"
	fileRules := []RuleExport{{Field: "title", Operator: "==", Value: "Firefly", Effect: "always_keep"}}
	tests := []struct {
		name     string
		sections ImportSections
		rules    []RuleExport
		want     []string
	}{
		{"integrations only", ImportSections{Integrations: true}, nil, []string{serenity}},
		{"rules selected but not in the file", ImportSections{Integrations: true, Rules: true}, nil, []string{serenity}},
		{"rules selected", ImportSections{Integrations: true, Rules: true}, fileRules, []string{firefly, serenity}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			database := setupTestDB(t)
			envelope := seedSonarrAndRadarr(t, database)
			envelope.Rules = tt.rules
			tt.sections.Mode = ImportModeSync
			preview, err := NewBackupService(database, newTestBus(t)).PreviewImport(envelope, tt.sections)
			if err != nil {
				t.Fatalf("PreviewImport: %v", err)
			}
			if preview.Deletions == nil || !slices.Equal(preview.Deletions.Rules, tt.want) {
				t.Errorf("deletions = %+v, want rules %v", preview.Deletions, tt.want)
			}
		})
	}
}

func TestPreviewImport_FailedRuleReadForRemovedIntegrations(t *testing.T) {
	database := setupTestDB(t)
	envelope := seedSonarrAndRadarr(t, database)
	dbtest.Fail(t, database, dbtest.Read, "custom_rules", 0)
	_, err := NewBackupService(database, newTestBus(t)).PreviewImport(envelope, ImportSections{Integrations: true, Mode: ImportModeSync})
	if !errors.Is(err, dbtest.ErrInjected) {
		t.Errorf("error = %v, want the database error", err)
	}
}
