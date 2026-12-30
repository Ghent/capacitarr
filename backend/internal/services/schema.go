package services

import (
	"fmt"
	"log/slog"

	"gorm.io/gorm"

	"capacitarr/internal/db"
)

// SchemaError describes a single schema validation failure.
type SchemaError struct {
	Table   string
	Column  string
	Problem string // "missing_table", "missing_column"
}

// String returns a human-readable description of the error.
func (e SchemaError) String() string {
	if e.Column != "" {
		return fmt.Sprintf("%s: %s.%s", e.Problem, e.Table, e.Column)
	}
	return fmt.Sprintf("%s: %s", e.Problem, e.Table)
}

// SchemaReport summarizes the results of the startup database checks.
type SchemaReport struct {
	IntegrityOK bool
	Errors      []SchemaError // non-empty = fatal, app must not start
}

// SchemaService validates database integrity and schema correctness at startup.
// It is a bootstrap component — not added to the service registry. It runs once
// during startup (after Goose migrations, before NewRegistry()), checks the
// database without changing it, then is discarded.
type SchemaService struct {
	database *gorm.DB
}

// NewSchemaService creates a SchemaService for startup schema validation.
func NewSchemaService(database *gorm.DB) *SchemaService {
	return &SchemaService{database: database}
}

// allModels lists every GORM model struct used in the application. New
// models must be appended here, or startup does not check their tables.
var allModels = []any{
	&db.AuthConfig{},
	&db.AuthSession{},
	&db.DiskGroup{},
	&db.IntegrationConfig{},
	&db.DiskGroupIntegration{},
	&db.DiskChoice{},
	&db.LibraryHistory{},
	&db.DeletionRecord{},
	&db.PreferenceSet{},
	&db.ScoringFactorWeight{},
	&db.CustomRule{},
	&db.ApprovalQueueItem{},
	&db.SunsetQueueItem{},
	&db.AuditLogEntry{},
	&db.EngineRunStats{},
	&db.LifetimeStats{},
	&db.NotificationConfig{},
	&db.ActivityEvent{},
	&db.RollupState{},
	&db.MediaCache{},
	&db.MediaServerMapping{},
}

// Validate runs the startup database checks:
//  1. PRAGMA integrity_check — detect SQLite file corruption
//  2. Schema check — verify all GORM models match the live schema
//
// It never creates what is missing. The migrations create every table, so a
// missing one means data was lost, and an empty replacement would hide that.
//
// Returns a SchemaReport. If report.Errors is non-empty, the app must not start.
func (s *SchemaService) Validate() (*SchemaReport, error) {
	report := &SchemaReport{}

	// Step 1: PRAGMA integrity_check
	if err := s.checkIntegrity(); err != nil {
		report.IntegrityOK = false
		return report, fmt.Errorf("database integrity check failed: %w", err)
	}
	report.IntegrityOK = true

	// Step 2: Schema check
	report.Errors = s.checkSchema()

	return report, nil
}

// checkIntegrity runs PRAGMA integrity_check and returns an error if the
// database file is corrupt.
func (s *SchemaService) checkIntegrity() error {
	var result string
	if err := s.database.Raw("PRAGMA integrity_check").Scan(&result).Error; err != nil {
		return fmt.Errorf("PRAGMA integrity_check query failed: %w", err)
	}
	if result != "ok" {
		return fmt.Errorf("PRAGMA integrity_check returned: %s", result)
	}
	slog.Info("Database integrity check passed", "component", "schema")
	return nil
}

// checkSchema checks that every GORM model's table and columns exist in the live
// database. Returns a slice of errors — if non-empty, the app must not start.
// Extra columns (present in DB but not in GORM model) are logged as warnings
// but not treated as errors.
func (s *SchemaService) checkSchema() []SchemaError {
	migrator := s.database.Migrator()
	var errors []SchemaError

	for _, model := range allModels {
		name := tableName(model)

		if !migrator.HasTable(model) {
			errors = append(errors, SchemaError{
				Table:   name,
				Problem: "missing_table",
			})
			continue // no point checking columns on a missing table
		}

		// Check each field in the GORM model has a corresponding column
		stmt := &gorm.Statement{DB: s.database}
		if err := stmt.Parse(model); err != nil {
			slog.Warn("Failed to parse GORM model for validation", "component", "schema", "model", name, "error", err)
			continue
		}

		for _, field := range stmt.Schema.Fields {
			// Skip fields that don't map to database columns
			if field.DBName == "" || field.DBName == "-" {
				continue
			}

			if !migrator.HasColumn(model, field.DBName) {
				errors = append(errors, SchemaError{
					Table:   name,
					Column:  field.DBName,
					Problem: "missing_column",
				})
			}
		}
	}

	return errors
}

// tableName extracts the GORM table name for a model, respecting any custom
// TableName() method.
func tableName(model any) string {
	if tabler, ok := model.(interface{ TableName() string }); ok {
		return tabler.TableName()
	}
	// Fallback: let GORM figure it out
	return fmt.Sprintf("%T", model)
}
