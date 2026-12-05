BEGIN;

-- Decision state for a compact /v1/route turn, keyed by the random route ID
-- that the x-weave-route-token carries, so the token itself holds no routing
-- or identity data. The first usage callback from the owning installation
-- consumes the row; rows stay until expiry so a callback from another
-- installation is always refused the same way. A claim that never
-- completes can be taken again after a short lease. The session-pin sweep deletes
-- expired rows.
CREATE TABLE router.route_decisions (
  route_id UUID PRIMARY KEY,
  installation_id UUID NOT NULL,
  session_key BYTEA NOT NULL CHECK (octet_length(session_key) = 16),
  pin_role VARCHAR NOT NULL,
  history_target VARCHAR NOT NULL CHECK (history_target IN ('switch_history', 'force_history')),
  routing_strategy VARCHAR NOT NULL,
  decided_model VARCHAR NOT NULL,
  decided_provider VARCHAR NOT NULL,
  decided_at TIMESTAMPTZ NOT NULL,
  prior_served_model VARCHAR NOT NULL DEFAULT '',
  session_ever_switched BOOLEAN NOT NULL DEFAULT FALSE,
  message_count INTEGER NOT NULL DEFAULT 0,
  cache_write_ttl_ms BIGINT NOT NULL DEFAULT 0,
  telemetry JSONB,
  consumed_at TIMESTAMPTZ,
  completed_at TIMESTAMPTZ,
  expires_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX route_decisions_expiry_idx ON router.route_decisions (expires_at);

COMMIT;
