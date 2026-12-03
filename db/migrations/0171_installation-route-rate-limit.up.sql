BEGIN;

-- Per-installation POST /v1/route request limit, enforced in the router by the
-- authenticated installation rather than the caller's IP. NULL uses the router's
-- ROUTER_ROUTE_DEFAULT_REQUESTS_PER_MINUTE (2000 in managed, no limit in selfhosted).
ALTER TABLE router.model_router_installations
  ADD COLUMN route_requests_per_minute INTEGER
  CHECK (route_requests_per_minute IS NULL OR route_requests_per_minute > 0);

COMMENT ON COLUMN router.model_router_installations.route_requests_per_minute IS 'POST /v1/route requests per minute across every router replica and serving channel; NULL uses the router default (ROUTER_ROUTE_DEFAULT_REQUESTS_PER_MINUTE)';

-- Shared per-minute request counts for the in-router limiter. Each replica
-- batches its local count and adds it here about once a second, then reads the
-- current and previous minute totals for a sliding-window estimate. Rows older
-- than a few minutes are deleted by the limiter.
CREATE TABLE router.installation_request_windows (
  installation_id UUID NOT NULL,
  window_start TIMESTAMPTZ NOT NULL,
  request_count BIGINT NOT NULL DEFAULT 0,
  PRIMARY KEY (installation_id, window_start)
);

CREATE INDEX installation_request_windows_window_start_idx
  ON router.installation_request_windows (window_start);

COMMIT;
