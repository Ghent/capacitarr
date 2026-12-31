-- +goose Up
-- Allow only known media types, as approval_queue does. Early versions did not check
-- the type of deletions requested through the API, so there can be others.
-- SQLite requires table recreation to add CHECK constraints.

-- The activity log keeps every entry. An unknown type becomes that of the app, because
-- each *arr app has only its own types. Seasons are recognized by their name. If the
-- app is not known either, the type is 'unknown', which only this table allows.
CREATE TABLE audit_log_new (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    media_name       TEXT    NOT NULL,
    media_type       TEXT    NOT NULL CHECK(media_type IN ('movie','show','season','episode','artist','book','unknown')),
    score_details    TEXT,
    action           TEXT    NOT NULL CHECK(action IN ('deleted','dry_delete','cancelled','pending_delete','failed')),
    size_bytes       INTEGER NOT NULL DEFAULT 0,
    score            REAL    NOT NULL DEFAULT 0,
    trigger          TEXT    NOT NULL DEFAULT 'engine',
    dry_run_reason   TEXT    NOT NULL DEFAULT '',
    integration_id   INTEGER REFERENCES integration_configs(id) ON DELETE SET NULL,
    disk_group_id    INTEGER REFERENCES disk_groups(id) ON DELETE SET NULL,
    collection_group TEXT    NOT NULL DEFAULT '',
    created_at       DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    external_id      TEXT    NOT NULL DEFAULT ''
);
INSERT INTO audit_log_new (
    id, media_name, media_type, score_details, action, size_bytes, score, trigger,
    dry_run_reason, integration_id, disk_group_id, collection_group, created_at, external_id
)
SELECT
    id, media_name,
    CASE WHEN media_type IN ('movie','show','season','episode','artist','book') THEN media_type
         ELSE CASE (SELECT type FROM integration_configs WHERE id = audit_log.integration_id)
              WHEN 'radarr' THEN 'movie'
              WHEN 'sonarr' THEN CASE WHEN media_name LIKE '% - Season %' THEN 'season' ELSE 'show' END
              WHEN 'lidarr' THEN 'artist'
              WHEN 'readarr' THEN 'book'
              ELSE 'unknown' END
    END,
    score_details, action, size_bytes, score, trigger,
    dry_run_reason, integration_id, disk_group_id, collection_group, created_at, external_id
FROM audit_log;
DROP TABLE audit_log;
ALTER TABLE audit_log_new RENAME TO audit_log;
CREATE INDEX idx_audit_log_media_name ON audit_log(media_name);
CREATE INDEX idx_audit_log_action ON audit_log(action);
CREATE INDEX idx_audit_log_created_at ON audit_log(created_at);
CREATE INDEX idx_audit_log_disk_group_id ON audit_log(disk_group_id);

-- An item of unknown type leaves the queue, so that nothing is deleted by a guess.
CREATE TABLE sunset_queue_new (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    media_name            TEXT NOT NULL,
    media_type            TEXT NOT NULL CHECK(media_type IN ('movie','show','season','episode','artist','book')),
    tmdb_id               INTEGER,
    integration_id        INTEGER REFERENCES integration_configs(id) ON DELETE CASCADE,
    external_id           TEXT,
    size_bytes            INTEGER NOT NULL DEFAULT 0,
    score                 REAL NOT NULL DEFAULT 0,
    score_details         TEXT,
    poster_url            TEXT,
    disk_group_id         INTEGER NOT NULL REFERENCES disk_groups(id) ON DELETE CASCADE,
    collection_group      TEXT,
    trigger               TEXT NOT NULL DEFAULT 'engine',
    deletion_date         DATE NOT NULL,
    label_applied         INTEGER NOT NULL DEFAULT 0,
    poster_overlay_active INTEGER NOT NULL DEFAULT 0,
    expired_at            DATETIME,
    status                TEXT NOT NULL DEFAULT 'pending',
    saved_at              DATETIME,
    saved_score           REAL NOT NULL DEFAULT 0,
    saved_reason          TEXT,
    created_at            DATETIME,
    updated_at            DATETIME
);
INSERT INTO sunset_queue_new (
    id, media_name, media_type, tmdb_id, integration_id, external_id, size_bytes, score, score_details,
    poster_url, disk_group_id, collection_group, trigger, deletion_date, label_applied, poster_overlay_active,
    expired_at, status, saved_at, saved_score, saved_reason, created_at, updated_at
)
SELECT
    id, media_name, media_type, tmdb_id, integration_id, external_id, size_bytes, score, score_details,
    poster_url, disk_group_id, collection_group, trigger, deletion_date, label_applied, poster_overlay_active,
    expired_at, status, saved_at, saved_score, saved_reason, created_at, updated_at
FROM sunset_queue
WHERE media_type IN ('movie','show','season','episode','artist','book');
DROP TABLE sunset_queue;
ALTER TABLE sunset_queue_new RENAME TO sunset_queue;
CREATE INDEX idx_sunset_queue_disk_group ON sunset_queue(disk_group_id);
CREATE INDEX idx_sunset_queue_tmdb_id ON sunset_queue(tmdb_id);
CREATE INDEX idx_sunset_queue_media_name ON sunset_queue(media_name);
CREATE INDEX idx_sunset_queue_deletion_date ON sunset_queue(deletion_date);
CREATE INDEX idx_sunset_queue_disk_group_status ON sunset_queue(disk_group_id, status);
CREATE UNIQUE INDEX idx_sunset_queue_identity ON sunset_queue(disk_group_id, integration_id, external_id);

-- +goose Down
CREATE TABLE audit_log_new (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    media_name       TEXT    NOT NULL,
    media_type       TEXT    NOT NULL,
    score_details    TEXT,
    action           TEXT    NOT NULL CHECK(action IN ('deleted','dry_delete','cancelled','pending_delete','failed')),
    size_bytes       INTEGER NOT NULL DEFAULT 0,
    score            REAL    NOT NULL DEFAULT 0,
    trigger          TEXT    NOT NULL DEFAULT 'engine',
    dry_run_reason   TEXT    NOT NULL DEFAULT '',
    integration_id   INTEGER REFERENCES integration_configs(id) ON DELETE SET NULL,
    disk_group_id    INTEGER REFERENCES disk_groups(id) ON DELETE SET NULL,
    collection_group TEXT    NOT NULL DEFAULT '',
    created_at       DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    external_id      TEXT    NOT NULL DEFAULT ''
);
INSERT INTO audit_log_new (
    id, media_name, media_type, score_details, action, size_bytes, score, trigger,
    dry_run_reason, integration_id, disk_group_id, collection_group, created_at, external_id
)
SELECT
    id, media_name, media_type, score_details, action, size_bytes, score, trigger,
    dry_run_reason, integration_id, disk_group_id, collection_group, created_at, external_id
FROM audit_log;
DROP TABLE audit_log;
ALTER TABLE audit_log_new RENAME TO audit_log;
CREATE INDEX idx_audit_log_media_name ON audit_log(media_name);
CREATE INDEX idx_audit_log_action ON audit_log(action);
CREATE INDEX idx_audit_log_created_at ON audit_log(created_at);
CREATE INDEX idx_audit_log_disk_group_id ON audit_log(disk_group_id);

CREATE TABLE sunset_queue_new (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    media_name            TEXT NOT NULL,
    media_type            TEXT NOT NULL,
    tmdb_id               INTEGER,
    integration_id        INTEGER REFERENCES integration_configs(id) ON DELETE CASCADE,
    external_id           TEXT,
    size_bytes            INTEGER NOT NULL DEFAULT 0,
    score                 REAL NOT NULL DEFAULT 0,
    score_details         TEXT,
    poster_url            TEXT,
    disk_group_id         INTEGER NOT NULL REFERENCES disk_groups(id) ON DELETE CASCADE,
    collection_group      TEXT,
    trigger               TEXT NOT NULL DEFAULT 'engine',
    deletion_date         DATE NOT NULL,
    label_applied         INTEGER NOT NULL DEFAULT 0,
    poster_overlay_active INTEGER NOT NULL DEFAULT 0,
    expired_at            DATETIME,
    status                TEXT NOT NULL DEFAULT 'pending',
    saved_at              DATETIME,
    saved_score           REAL NOT NULL DEFAULT 0,
    saved_reason          TEXT,
    created_at            DATETIME,
    updated_at            DATETIME
);
INSERT INTO sunset_queue_new (
    id, media_name, media_type, tmdb_id, integration_id, external_id, size_bytes, score, score_details,
    poster_url, disk_group_id, collection_group, trigger, deletion_date, label_applied, poster_overlay_active,
    expired_at, status, saved_at, saved_score, saved_reason, created_at, updated_at
)
SELECT
    id, media_name, media_type, tmdb_id, integration_id, external_id, size_bytes, score, score_details,
    poster_url, disk_group_id, collection_group, trigger, deletion_date, label_applied, poster_overlay_active,
    expired_at, status, saved_at, saved_score, saved_reason, created_at, updated_at
FROM sunset_queue;
DROP TABLE sunset_queue;
ALTER TABLE sunset_queue_new RENAME TO sunset_queue;
CREATE INDEX idx_sunset_queue_disk_group ON sunset_queue(disk_group_id);
CREATE INDEX idx_sunset_queue_tmdb_id ON sunset_queue(tmdb_id);
CREATE INDEX idx_sunset_queue_media_name ON sunset_queue(media_name);
CREATE INDEX idx_sunset_queue_deletion_date ON sunset_queue(deletion_date);
CREATE INDEX idx_sunset_queue_disk_group_status ON sunset_queue(disk_group_id, status);
CREATE UNIQUE INDEX idx_sunset_queue_identity ON sunset_queue(disk_group_id, integration_id, external_id);
