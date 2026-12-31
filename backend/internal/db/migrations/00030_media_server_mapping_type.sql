-- +goose Up
-- TMDb numbers movies and shows separately, so a movie and a show can have the same
-- ID. Make the media type part of the key, so both can have a mapping. The table is
-- a copy of what the media servers report, and the next engine run fills it again.
DROP TABLE media_server_mappings;
CREATE TABLE media_server_mappings (
    tmdb_id          INTEGER NOT NULL,
    media_type       TEXT NOT NULL CHECK(media_type IN ('movie','show')),
    integration_id   INTEGER NOT NULL,
    native_id        TEXT NOT NULL,
    title            TEXT NOT NULL DEFAULT '',
    updated_at       DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (tmdb_id, media_type, integration_id),
    FOREIGN KEY (integration_id) REFERENCES integration_configs(id) ON DELETE CASCADE
);
CREATE INDEX idx_msm_integration ON media_server_mappings(integration_id);
CREATE INDEX idx_msm_updated ON media_server_mappings(updated_at);

-- +goose Down
DROP TABLE media_server_mappings;
CREATE TABLE media_server_mappings (
    tmdb_id          INTEGER NOT NULL,
    integration_id   INTEGER NOT NULL,
    native_id        TEXT NOT NULL,
    media_type       TEXT NOT NULL DEFAULT 'movie',
    title            TEXT NOT NULL DEFAULT '',
    updated_at       DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (tmdb_id, integration_id),
    FOREIGN KEY (integration_id) REFERENCES integration_configs(id) ON DELETE CASCADE
);
CREATE INDEX idx_msm_integration ON media_server_mappings(integration_id);
CREATE INDEX idx_msm_updated ON media_server_mappings(updated_at);
