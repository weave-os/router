-- Claim an unexpired decision for the calling installation exactly once.
-- Concurrent callbacks re-check consumed_at under the row lock, so only one
-- of them gets the row.
-- name: ClaimRouteDecision :one
UPDATE router.route_decisions
SET consumed_at = CURRENT_TIMESTAMP
WHERE route_id = @route_id::uuid
  AND installation_id = @installation_id::uuid
  AND consumed_at IS NULL
  AND expires_at > CURRENT_TIMESTAMP
RETURNING *;

-- Owner of an unexpired decision, consumed or not. Used only to refuse a
-- callback from another installation.
-- name: GetRouteDecisionInstallation :one
SELECT installation_id FROM router.route_decisions
WHERE route_id = @route_id::uuid
  AND expires_at > CURRENT_TIMESTAMP;

-- Record a compact /v1/route decision. The expiry uses the database clock that
-- consume and sweep compare against.
-- name: InsertRouteDecision :exec
INSERT INTO router.route_decisions (
  route_id, installation_id, session_key, pin_role, history_target, routing_strategy,
  decided_model, decided_provider, decided_at, replaces_turn_ended_at, replaces_served_model,
  prior_served_model, session_ever_switched, message_count, cache_write_ttl_ms, telemetry, expires_at
) VALUES (
  @route_id::uuid, @installation_id::uuid, @session_key::bytea, @pin_role::varchar, @history_target::varchar, @routing_strategy::varchar,
  @decided_model::varchar, @decided_provider::varchar, @decided_at::timestamptz, sqlc.narg(replaces_turn_ended_at)::timestamptz, @replaces_served_model::varchar,
  @prior_served_model::varchar, @session_ever_switched::boolean, @message_count::int, @cache_write_ttl_ms::bigint, sqlc.narg(telemetry)::jsonb,
  CURRENT_TIMESTAMP + make_interval(secs => @ttl_seconds::double precision)
);

-- Return a consumed decision when recording its usage failed, so the
-- gateway's retry can apply it.
-- name: ReleaseRouteDecision :exec
UPDATE router.route_decisions
SET consumed_at = NULL
WHERE route_id = @route_id::uuid
  AND installation_id = @installation_id::uuid;

-- name: SweepExpiredRouteDecisions :exec
DELETE FROM router.route_decisions
WHERE expires_at <= CURRENT_TIMESTAMP;
