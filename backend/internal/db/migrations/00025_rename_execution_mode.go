// Package migrations holds the numbered database migrations. Most are SQL files,
// which the db package embeds. A migration is written in Go only when it needs
// logic that SQL cannot express, and it registers itself with Goose on import.
package migrations

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(upRenameExecutionMode, downRenameExecutionMode)
}

// upRenameExecutionMode renames preference_sets.execution_mode to
// default_disk_group_mode. It checks for the column first, because releases from
// v3.1.0 to v4.0.0 renamed it at startup without recording a migration.
//
// The old value was the mode for every disk group. It is reset to dry-run so
// that new disk groups do not start deleting because of it. Databases that
// already have the new name keep their setting.
func upRenameExecutionMode(ctx context.Context, tx *sql.Tx) error {
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM pragma_table_info('preference_sets') WHERE name = 'execution_mode'").Scan(&count); err != nil {
		return fmt.Errorf("look for execution_mode: %w", err)
	}
	if count == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, "ALTER TABLE preference_sets RENAME COLUMN execution_mode TO default_disk_group_mode"); err != nil {
		return fmt.Errorf("rename execution_mode: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE preference_sets SET default_disk_group_mode = 'dry-run'"); err != nil {
		return fmt.Errorf("reset default_disk_group_mode: %w", err)
	}
	return nil
}

func downRenameExecutionMode(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, "ALTER TABLE preference_sets RENAME COLUMN default_disk_group_mode TO execution_mode")
	return err
}
