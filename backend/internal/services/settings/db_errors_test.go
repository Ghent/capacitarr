package settings

import (
	"errors"
	"testing"

	"capacitarr/internal/db"
	"capacitarr/internal/db/dbtest"
)

func TestPreferences_FailedReadChangesNothing(t *testing.T) {
	off, days, label := false, 7, "leaving"
	patch := map[string]func(*SettingsService) error{
		"engine": func(s *SettingsService) error {
			_, err := s.PatchEnginePreferences(EnginePreferencePatch{DeletionsEnabled: &off})
			return err
		},
		"sunset": func(s *SettingsService) error {
			_, err := s.PatchSunsetPreferences(SunsetPreferencePatch{SunsetLabel: &label})
			return err
		},
		"content": func(s *SettingsService) error {
			_, err := s.PatchContentPreferences(ContentPreferencePatch{StaleContentDays: &days})
			return err
		},
		"advanced": func(s *SettingsService) error {
			_, err := s.PatchAdvancedPreferences(AdvancedPreferencePatch{AuditLogRetentionDays: &days})
			return err
		},
	}
	for name, run := range patch {
		// The first read is the snapshot, the second the reload.
		for skip, read := range []string{"snapshot", "reload"} {
			t.Run(name+" "+read, func(t *testing.T) {
				database := setupTestDB(t)
				svc := NewSettingsService(database, newTestBus(t))
				before, err := svc.GetPreferences()
				if err != nil {
					t.Fatalf("GetPreferences: %v", err)
				}

				restore := dbtest.Fail(t, database, dbtest.Read, "preference_sets", skip)
				err = run(svc)
				restore()
				if !errors.Is(err, dbtest.ErrInjected) {
					t.Errorf("error = %v, want the database error", err)
				}
				after, err := svc.GetPreferences()
				if err != nil {
					t.Fatalf("GetPreferences: %v", err)
				}
				if after != before {
					t.Errorf("preferences changed despite the error: %+v", after)
				}
			})
		}
	}
}

func TestUpdatePreferences_FailedSnapshotSavesNothing(t *testing.T) {
	database := setupTestDB(t)
	svc := NewSettingsService(database, newTestBus(t))
	restore := dbtest.Fail(t, database, dbtest.Read, "preference_sets", 0)
	_, err := svc.UpdatePreferences(db.PreferenceSet{LogLevel: db.LogLevelInfo, AuditLogRetentionDays: 99})
	restore()
	if !errors.Is(err, dbtest.ErrInjected) {
		t.Errorf("error = %v, want the database error", err)
	}
	if prefs, err := svc.GetPreferences(); err != nil || prefs.AuditLogRetentionDays == 99 {
		t.Errorf("retention = %d, err = %v; want it unchanged", prefs.AuditLogRetentionDays, err)
	}
}
