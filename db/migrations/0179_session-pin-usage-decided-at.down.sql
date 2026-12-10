BEGIN;

ALTER TABLE router.session_pins DROP COLUMN last_usage_decided_at;

COMMIT;
