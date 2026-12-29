package services

import (
	"testing"
)

// ─── Schema validation tests ────────────────────────────────────────────────
// These tests exercise the SchemaService that runs at startup to verify
// database integrity and schema correctness. They use the same in-memory
// SQLite setup as other service tests (Goose migrations).

// TestSchemaValidate_ValidSchema verifies that a freshly migrated
// database passes the full Validate cycle with no errors.
func TestSchemaValidate_ValidSchema(t *testing.T) {
	database := setupTestDB(t)
	svc := NewSchemaService(database)

	report, err := svc.Validate()
	if err != nil {
		t.Fatalf("Validate returned error: %v", err)
	}

	if !report.IntegrityOK {
		t.Error("expected IntegrityOK=true on fresh database")
	}

	if len(report.Errors) != 0 {
		for _, e := range report.Errors {
			t.Errorf("unexpected schema error: %s", e.String())
		}
		t.Fatalf("expected 0 schema errors, got %d", len(report.Errors))
	}
}

// TestSchemaValidate_MissingColumn verifies that the validator detects a
// missing column when one is dropped from an existing table.
func TestSchemaValidate_MissingColumn(t *testing.T) {
	database := setupTestDB(t)
	svc := NewSchemaService(database)

	// Drop the "item_count" column from media_cache by recreating the table
	// without it. SQLite does not support DROP COLUMN on older versions, so
	// we use the standard SQLite table-rebuild pattern.
	stmts := []string{
		"CREATE TABLE media_cache_backup (id INTEGER PRIMARY KEY, preview_json TEXT NOT NULL, updated_at DATETIME)",
		"INSERT INTO media_cache_backup SELECT id, preview_json, updated_at FROM media_cache",
		"DROP TABLE media_cache",
		"ALTER TABLE media_cache_backup RENAME TO media_cache",
	}
	for _, stmt := range stmts {
		if err := database.Exec(stmt).Error; err != nil {
			t.Fatalf("Failed to tamper with media_cache: %v (stmt: %s)", err, stmt)
		}
	}

	errors := svc.checkSchema()

	// Expect at least one missing_column error for media_cache.item_count
	found := false
	for _, e := range errors {
		if e.Table == "media_cache" && e.Column == "item_count" && e.Problem == "missing_column" {
			found = true
		}
	}
	if !found {
		t.Error("expected missing_column error for media_cache.item_count")
		for _, e := range errors {
			t.Logf("  got: %s", e.String())
		}
	}
}

// TestSchemaValidate_ExtraColumnTolerated verifies that an extra column in
// the database (not in the GORM model) does not produce an error. GORM
// ignores extra columns, so the validator should too.
func TestSchemaValidate_ExtraColumnTolerated(t *testing.T) {
	database := setupTestDB(t)
	svc := NewSchemaService(database)

	// Add an extra column to media_cache that has no corresponding GORM field.
	if err := database.Exec("ALTER TABLE media_cache ADD COLUMN extra_column TEXT DEFAULT 'Serenity'").Error; err != nil {
		t.Fatalf("Failed to add extra column: %v", err)
	}

	errors := svc.checkSchema()

	// No errors should be reported — extra columns are tolerated.
	for _, e := range errors {
		if e.Table == "media_cache" {
			t.Errorf("unexpected error on media_cache with extra column: %s", e.String())
		}
	}

	if len(errors) != 0 {
		t.Errorf("expected 0 schema errors, got %d", len(errors))
		for _, e := range errors {
			t.Logf("  got: %s", e.String())
		}
	}
}

// TestSchemaValidate_MissingTable verifies that a missing table is reported and
// not replaced by an empty one, which would hide the lost data.
func TestSchemaValidate_MissingTable(t *testing.T) {
	database := setupTestDB(t)
	svc := NewSchemaService(database)

	// Drop the media_cache table entirely.
	if err := database.Exec("DROP TABLE media_cache").Error; err != nil {
		t.Fatalf("Failed to drop media_cache table: %v", err)
	}

	report, err := svc.Validate()
	if err != nil {
		t.Fatalf("Validate returned error: %v", err)
	}
	errors := report.Errors

	// Expect a missing_table error for media_cache
	found := false
	for _, e := range errors {
		if e.Table == "media_cache" && e.Problem == "missing_table" {
			found = true
		}
	}
	if !found {
		t.Error("expected missing_table error for media_cache")
		for _, e := range errors {
			t.Logf("  got: %s", e.String())
		}
	}
	if database.Migrator().HasTable("media_cache") {
		t.Error("Validate recreated the missing table")
	}
}

// TestSchemaError_String verifies the human-readable output of SchemaError.
func TestSchemaError_String(t *testing.T) {
	tests := []struct {
		name     string
		err      SchemaError
		expected string
	}{
		{
			name:     "missing table",
			err:      SchemaError{Table: "media_cache", Problem: "missing_table"},
			expected: "missing_table: media_cache",
		},
		{
			name:     "missing column",
			err:      SchemaError{Table: "media_cache", Column: "item_count", Problem: "missing_column"},
			expected: "missing_column: media_cache.item_count",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.err.String()
			if got != tt.expected {
				t.Errorf("expected %q, got %q", tt.expected, got)
			}
		})
	}
}
