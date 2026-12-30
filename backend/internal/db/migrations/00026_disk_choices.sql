-- +goose Up
-- Apps in separate containers can report the same path for different disks. The
-- path and a disk number now identify a disk group. Existing groups are disk 1.
ALTER TABLE disk_groups ADD COLUMN disk_number INTEGER NOT NULL DEFAULT 1;
DROP INDEX idx_disk_groups_mount_path;
CREATE UNIQUE INDEX idx_disk_groups_mount_disk ON disk_groups(mount_path, disk_number);

-- Which disk an app uses at a path, as chosen by the user. 0 means that the user
-- was asked and has not answered yet. This does not refer to a disk group, because
-- groups are removed while an app is offline for long.
CREATE TABLE disk_choices (
    mount_path     TEXT    NOT NULL,
    integration_id INTEGER NOT NULL REFERENCES integration_configs(id) ON DELETE CASCADE,
    disk_number    INTEGER NOT NULL CHECK (disk_number >= 0),
    PRIMARY KEY (mount_path, integration_id)
);

-- +goose Down
DROP TABLE disk_choices;
-- Only one group per path can be kept.
DELETE FROM disk_groups WHERE EXISTS (
    SELECT 1 FROM disk_groups AS other
    WHERE other.mount_path = disk_groups.mount_path AND other.disk_number < disk_groups.disk_number
);
DROP INDEX idx_disk_groups_mount_disk;
ALTER TABLE disk_groups DROP COLUMN disk_number;
CREATE UNIQUE INDEX idx_disk_groups_mount_path ON disk_groups(mount_path);
