package db

import (
	"database/sql"
	"embed"
	"fmt"
	"log/slog"

	"github.com/pressly/goose/v3"

	_ "capacitarr/internal/db/migrations" // register the Go migrations
)

//go:embed migrations/*.sql
var embedMigrations embed.FS

// RunMigrations applies all pending Goose migrations: the embedded SQL files and
// the Go migrations registered by the migrations package.
// For existing databases the baseline migration (00001) is a no-op because every
// statement uses IF NOT EXISTS / INSERT OR IGNORE. For fresh installs it creates
// the full schema.
//
// Migrations are the only place that changes the schema of existing tables. See
// "Database changes" in docs/development.md.
func RunMigrations(sqlDB *sql.DB) error {
	goose.SetBaseFS(embedMigrations)

	if err := goose.SetDialect("sqlite3"); err != nil {
		return fmt.Errorf("goose set dialect: %w", err)
	}

	if err := goose.Up(sqlDB, "migrations"); err != nil {
		return fmt.Errorf("goose up: %w", err)
	}

	slog.Info("Database migrations applied successfully", "component", "db")
	return nil
}

// RunMigrationsDown rolls back all Goose migrations to version 0.
// This is used only in tests to verify migration reversibility.
func RunMigrationsDown(sqlDB *sql.DB) error {
	goose.SetBaseFS(embedMigrations)

	if err := goose.SetDialect("sqlite3"); err != nil {
		return fmt.Errorf("goose set dialect: %w", err)
	}

	if err := goose.DownTo(sqlDB, "migrations", 0); err != nil {
		return fmt.Errorf("goose down: %w", err)
	}

	return nil
}
