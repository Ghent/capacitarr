-- +goose Up
-- Set while automatic cleanup of a disk group is paused, because its apps report
-- different numbers and the user has not said yet whether they share the disk.
ALTER TABLE disk_groups ADD COLUMN awaiting_disk_choice BOOLEAN NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE disk_groups DROP COLUMN awaiting_disk_choice;
