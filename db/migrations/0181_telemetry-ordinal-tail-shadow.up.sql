BEGIN;
ALTER TABLE router.model_router_request_telemetry ADD COLUMN ordinal_tail_shadow jsonb;
COMMIT;
