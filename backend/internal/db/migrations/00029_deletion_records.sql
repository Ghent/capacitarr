-- +goose Up
-- One small record for each deleted item, for the dashboard chart. The activity log
-- can be set to keep its entries for a shorter time than the chart shows.
CREATE TABLE deletion_records (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    disk_group_id INTEGER  NOT NULL REFERENCES disk_groups(id) ON DELETE CASCADE,
    size_bytes    INTEGER  NOT NULL DEFAULT 0,
    deleted_at    DATETIME NOT NULL
);
CREATE INDEX idx_deletion_records_disk_group_id ON deletion_records(disk_group_id);
CREATE INDEX idx_deletion_records_deleted_at ON deletion_records(deleted_at);
INSERT INTO deletion_records (disk_group_id, size_bytes, deleted_at)
SELECT disk_group_id, size_bytes, created_at FROM audit_log
WHERE action = 'deleted' AND disk_group_id IS NOT NULL
ORDER BY id;

-- +goose Down
DROP TABLE deletion_records;
