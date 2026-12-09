BEGIN;

-- Links an OpenAI Responses response ID, reported on /v1/route/usage, to the
-- session key of the compact decision that served it. A later
-- /v1/route/responses turn that sends only previous_response_id reuses that
-- session key, so its session pin survives a continuation without history.
-- response_digest hashes the caller's credential identity with the response
-- ID, so one credential cannot resume another credential's session. The
-- session-pin sweep deletes expired rows.
CREATE TABLE router.route_response_sessions (
  installation_id UUID NOT NULL,
  response_digest BYTEA NOT NULL CHECK (octet_length(response_digest) = 32),
  session_key BYTEA NOT NULL CHECK (octet_length(session_key) = 16),
  expires_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (installation_id, response_digest)
);

CREATE INDEX route_response_sessions_expiry_idx ON router.route_response_sessions (expires_at);

COMMIT;
