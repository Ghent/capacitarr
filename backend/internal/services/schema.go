package services

import (
	"fmt"
	"log/slog"
	"strings"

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

// SchemaReport summarizes the results of a schema validation and repair cycle.
type SchemaReport struct {
	IntegrityOK    bool
	RepairsApplied []string      // e.g., "created table media_cache"
	Errors         []SchemaError // non-empty = fatal, app must not start
}

// SchemaService validates database integrity and schema correctness at startup.
// It is a bootstrap component — not added to the service registry. It runs once
// during startup (after Goose migrations, before NewRegistry()), performs
// validation and repair, then is discarded.
type SchemaService struct {
	database *gorm.DB
}

// NewSchemaService creates a SchemaService for startup schema validation.
func NewSchemaService(database *gorm.DB) *SchemaService {
	return &SchemaService{database: database}
}

// allModels lists every GORM model struct used in the application. Used by
// repair() for AutoMigrate and by validate() for schema comparison. New models
// must be appended here — the schema_test.go TestAllModelsComplete test verifies
// this list stays in sync with the actual database tables.
var allModels = []any{
	&db.AuthConfig{},
	&db.AuthSession{},
	&db.DiskGroup{},
	&db.IntegrationConfig{},
	&db.DiskGroupIntegration{},
	&db.LibraryHistory{},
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

// ValidateAndRepair runs the full startup schema validation sequence:
//  1. PRAGMA integrity_check — detect SQLite file corruption
//  2. AutoMigrate — additive repair for missing tables
//  3. Schema validation — verify all GORM models match the live schema
//
// Returns a SchemaReport. If report.Errors is non-empty, the app must not start.
func (s *SchemaService) ValidateAndRepair() (*SchemaReport, error) {
	report := &SchemaReport{}

	// Step 1: PRAGMA integrity_check
	if err := s.checkIntegrity(); err != nil {
		report.IntegrityOK = false
		return report, fmt.Errorf("database integrity check failed: %w", err)
	}
	report.IntegrityOK = true

	// Step 2: AutoMigrate — additive repair
	repairs := s.repair()
	report.RepairsApplied = repairs

	// Step 3: Schema validation
	report.Errors = s.validate()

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

// repair creates missing tables using AutoMigrate. Only tables that do NOT
// already exist are passed to AutoMigrate. Tables that exist are managed by
// Goose migrations and must NOT be touched — GORM's AutoMigrate on SQLite
// triggers destructive temp-table rebuilds when it detects DDL differences
// between GORM tags and the Goose-created schema (e.g., NOT NULL, DEFAULT
// clauses, comment syntax). This causes data loss: the rebuild copies only
// columns it knows about, resetting user-customized values (like thresholds)
// to schema defaults.
func (s *SchemaService) repair() []string {
	migrator := s.database.Migrator()
	var repairs []string

	// Collect only models whose tables are missing
	var missingModels []any
	for _, model := range allModels {
		if !migrator.HasTable(model) {
			missingModels = append(missingModels, model)
		}
	}

	if len(missingModels) == 0 {
		return repairs
	}

	// Run AutoMigrate only on missing tables
	if err := s.database.AutoMigrate(missingModels...); err != nil {
		slog.Error("AutoMigrate failed", "component", "schema", "error", err)
		return repairs
	}

	// Report what was created
	for _, model := range missingModels {
		name := tableName(model)
		if migrator.HasTable(model) {
			repairs = append(repairs, fmt.Sprintf("created table %s", name))
		}
	}

	if len(repairs) > 0 {
		slog.Info("AutoMigrate created missing tables", "component", "schema", "repairs", strings.Join(repairs, ", "))
	}

	return repairs
}

// validate checks that every GORM model's table and columns exist in the live
// database. Returns a slice of errors — if non-empty, the app must not start.
// Extra columns (present in DB but not in GORM model) are logged as warnings
// but not treated as errors.
func (s *SchemaService) validate() []SchemaError {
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
