-- +goose Up
-- Dry-run audit rows are matched on (disk_group_id, integration_id, external_id).
ALTER TABLE audit_log ADD COLUMN external_id TEXT NOT NULL DEFAULT '';

-- Snoozes created from the deletion queue used to be saved without an external
-- ID, because they were matched on title and type. Fill it in from the saved
-- library, but only when exactly one item matches.
UPDATE approval_queue SET external_id = COALESCE((
    SELECT MIN(json_extract(j.value, '$.item.externalId'))
    FROM media_cache AS m,
         json_each(CASE WHEN json_valid(m.preview_json) THEN m.preview_json ELSE '{}' END, '$.items') AS j
    WHERE json_extract(j.value, '$.item.title') = approval_queue.media_name
      AND json_extract(j.value, '$.item.type') = approval_queue.media_type
      AND json_extract(j.value, '$.item.integrationId') = approval_queue.integration_id
    HAVING COUNT(DISTINCT json_extract(j.value, '$.item.externalId')) = 1
), '')
WHERE external_id = '' AND status = 'rejected';

-- +goose Down
ALTER TABLE audit_log DROP COLUMN external_id;
