-- +goose Up
-- Sunset items used to stay claimed (expired_at set) after their deletion failed
-- or was cancelled, and were never looked at again. The database does not show
-- which of the two happened, so give each one a fresh countdown instead of
-- deleting something the owner may have chosen to keep.
UPDATE sunset_queue
SET expired_at = NULL,
    status = 'pending',
    deletion_date = strftime('%Y-%m-%dT%H:%M:%fZ', 'now',
        '+' || COALESCE((SELECT sunset_days FROM preference_sets WHERE id = 1), 30) || ' days')
WHERE expired_at IS NOT NULL;

-- +goose Down
-- The previous claims are not worth restoring.
SELECT 1;
