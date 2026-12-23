-- +goose Up
-- Signed-in sessions. A JWT is only accepted while its session row exists.

CREATE TABLE IF NOT EXISTS auth_sessions (
    id         TEXT     PRIMARY KEY,
    created_at DATETIME NOT NULL,
    expires_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_auth_sessions_expires_at ON auth_sessions(expires_at);

-- How long a sign-in lasts. Applies to sessions created after a change.
ALTER TABLE preference_sets ADD COLUMN session_lifetime_days INTEGER NOT NULL DEFAULT 1;

-- +goose Down
ALTER TABLE preference_sets DROP COLUMN session_lifetime_days;
DROP TABLE IF EXISTS auth_sessions;
