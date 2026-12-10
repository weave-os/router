BEGIN;

-- Decision time of the last /v1/route/usage report applied to this row. A late
-- report for an older forced decision must not overwrite a newer one. Kept
-- apart from last_turn_ended_at, which holds the usage time cache age reads.
ALTER TABLE router.session_pins
  ADD COLUMN last_usage_decided_at TIMESTAMPTZ;

COMMIT;
