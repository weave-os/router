BEGIN;
ALTER TABLE router.model_router_request_telemetry DROP COLUMN ordinal_tail_shadow;
COMMIT;
