BEGIN;
-- Roll back the serving binary first: its telemetry INSERT names
-- ordinal_tail_shadow, so every insert fails once this column is gone.
-- Destructive: discards every stored ordinal tail shadow.
ALTER TABLE router.model_router_request_telemetry DROP COLUMN ordinal_tail_shadow;
COMMIT;
