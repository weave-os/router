-- Lists every runtime-managed upstream gateway issuer, including disabled
-- ones, so a disabled row still shadows a static entry with the same issuer.
-- name: ListUpstreamGatewayIssuers :many
SELECT issuer, audience, subjects, algorithms, max_lifetime_seconds, leeway_seconds,
       session_issuer_kid, session_headers, surfaces, disabled_at
FROM router.upstream_gateway_issuers
ORDER BY issuer;

-- Lists the unrevoked public keys of every runtime-managed issuer.
-- name: ListActiveUpstreamGatewayPublicKeys :many
SELECT issuer, kid, public_key_pem
FROM router.upstream_gateway_public_keys
WHERE revoked_at IS NULL
ORDER BY issuer, created_at, kid;

-- Creates or replaces an issuer's verification settings and re-enables it.
-- name: UpsertUpstreamGatewayIssuer :exec
INSERT INTO router.upstream_gateway_issuers (
  issuer, audience, subjects, algorithms, max_lifetime_seconds, leeway_seconds,
  session_issuer_kid, session_headers, surfaces
) VALUES (
  @issuer, @audience, @subjects::text[], @algorithms::text[], @max_lifetime_seconds, @leeway_seconds,
  @session_issuer_kid, @session_headers::text[], @surfaces::text[]
)
ON CONFLICT (issuer) DO UPDATE SET
  audience = EXCLUDED.audience,
  subjects = EXCLUDED.subjects,
  algorithms = EXCLUDED.algorithms,
  max_lifetime_seconds = EXCLUDED.max_lifetime_seconds,
  leeway_seconds = EXCLUDED.leeway_seconds,
  session_issuer_kid = EXCLUDED.session_issuer_kid,
  session_headers = EXCLUDED.session_headers,
  surfaces = EXCLUDED.surfaces,
  disabled_at = NULL,
  updated_at = NOW();

-- Disables an issuer so its tokens are rejected even if a static entry names it.
-- name: DisableUpstreamGatewayIssuer :execrows
UPDATE router.upstream_gateway_issuers
SET disabled_at = COALESCE(disabled_at, NOW()), updated_at = NOW()
WHERE issuer = @issuer;

-- Adds a public key to an issuer, reactivating it if it was revoked.
-- name: AddUpstreamGatewayPublicKey :execrows
INSERT INTO router.upstream_gateway_public_keys (issuer, kid, public_key_pem)
SELECT issuers.issuer, @kid, @public_key_pem
FROM router.upstream_gateway_issuers AS issuers
WHERE issuers.issuer = @issuer
ON CONFLICT (issuer, kid) DO UPDATE SET revoked_at = NULL;

-- Revokes one of an issuer's public keys.
-- name: MarkUpstreamGatewayPublicKeyRevoked :execrows
UPDATE router.upstream_gateway_public_keys
SET revoked_at = NOW()
WHERE issuer = @issuer AND kid = @kid AND revoked_at IS NULL;
