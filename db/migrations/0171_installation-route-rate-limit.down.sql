BEGIN;

DROP TABLE router.installation_request_windows;

ALTER TABLE router.model_router_installations
  DROP COLUMN route_requests_per_minute;

COMMIT;
