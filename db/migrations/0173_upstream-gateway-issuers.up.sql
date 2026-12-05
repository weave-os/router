BEGIN;

-- Static-key upstream gateway issuers managed at runtime through the internal
-- admin API. A row here replaces a ROUTER_UPSTREAM_GATEWAY_ISSUERS entry with
-- the same issuer; a disabled row, or one without an active key, rejects every
-- token from that issuer. Routers re-read these tables about once a minute.
-- retired_session_issuer_kids keeps every session issuer the row was bound to
-- before, so sessions minted under a replaced binding keep being rejected.
CREATE TABLE router.upstream_gateway_issuers (
  issuer TEXT PRIMARY KEY CHECK (issuer <> ''),
  audience TEXT NOT NULL CHECK (audience <> ''),
  subjects TEXT[] NOT NULL CHECK (cardinality(subjects) > 0),
  algorithms TEXT[] NOT NULL CHECK (cardinality(algorithms) > 0),
  max_lifetime_seconds INTEGER NOT NULL CHECK (max_lifetime_seconds > 0),
  leeway_seconds INTEGER NOT NULL CHECK (leeway_seconds > 0),
  session_issuer_kid TEXT NOT NULL UNIQUE CHECK (session_issuer_kid <> ''),
  retired_session_issuer_kids TEXT[] NOT NULL DEFAULT '{}',
  session_headers TEXT[] NOT NULL DEFAULT '{}',
  surfaces TEXT[] NOT NULL CHECK (cardinality(surfaces) > 0),
  disabled_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- PEM public keys for an issuer. kid is the SHA256: fingerprint of the key's
-- DER encoding, computed by the router on insert; revoked keys stay for audit.
CREATE TABLE router.upstream_gateway_public_keys (
  issuer TEXT NOT NULL REFERENCES router.upstream_gateway_issuers (issuer) ON DELETE CASCADE,
  kid TEXT NOT NULL,
  public_key_pem TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  revoked_at TIMESTAMPTZ,
  PRIMARY KEY (issuer, kid)
);

-- Session issuers of deleted issuer rows, so sessions minted under a deleted
-- binding keep being rejected instead of running as plain sessions.
CREATE TABLE router.upstream_gateway_retired_session_issuers (
  session_issuer_kid TEXT PRIMARY KEY CHECK (session_issuer_kid <> ''),
  retired_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMIT;
