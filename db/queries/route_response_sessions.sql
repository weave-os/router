-- Link a reported Responses response ID to the session that served it. The
-- expiry uses the database clock that lookup and sweep compare against.
-- name: UpsertRouteResponseSession :exec
INSERT INTO router.route_response_sessions (installation_id, response_digest, session_key, expires_at)
VALUES (@installation_id::uuid, @response_digest::bytea, @session_key::bytea, CURRENT_TIMESTAMP + make_interval(secs => @ttl_seconds::double precision))
ON CONFLICT (installation_id, response_digest) DO UPDATE
SET session_key = EXCLUDED.session_key, expires_at = EXCLUDED.expires_at;

-- name: GetRouteResponseSession :one
SELECT session_key FROM router.route_response_sessions
WHERE installation_id = @installation_id::uuid
  AND response_digest = @response_digest::bytea
  AND expires_at > CURRENT_TIMESTAMP;

-- name: SweepExpiredRouteResponseSessions :exec
DELETE FROM router.route_response_sessions
WHERE expires_at <= CURRENT_TIMESTAMP;
