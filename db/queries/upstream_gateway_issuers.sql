-- Lists every runtime-managed upstream gateway issuer, including disabled
-- ones, so a disabled row still shadows a static entry with the same issuer.
-- Active keys are read in the same statement so a key is never paired with
-- settings from a different revision of its issuer.
-- name: ListUpstreamGatewayIssuers :many
SELECT issuers.issuer, issuers.audience, issuers.subjects, issuers.algorithms,
       issuers.max_lifetime_seconds, issuers.leeway_seconds, issuers.session_issuer_kid,
       issuers.retired_session_issuer_kids, issuers.session_headers, issuers.surfaces, issuers.disabled_at,
       COALESCE(array_agg(public_keys.kid ORDER BY public_keys.created_at, public_keys.kid)
         FILTER (WHERE public_keys.kid IS NOT NULL), '{}')::text[] AS public_key_kids,
       COALESCE(array_agg(public_keys.public_key_pem ORDER BY public_keys.created_at, public_keys.kid)
         FILTER (WHERE public_keys.kid IS NOT NULL), '{}')::text[] AS public_key_pems
FROM router.upstream_gateway_issuers AS issuers
LEFT JOIN router.upstream_gateway_public_keys AS public_keys
  ON public_keys.issuer = issuers.issuer AND public_keys.revoked_at IS NULL
GROUP BY issuers.issuer
ORDER BY issuers.issuer;

-- Creates or replaces an issuer's verification settings and re-enables it. A
-- replaced session issuer moves to retired_session_issuer_kids.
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
  retired_session_issuer_kids = array_remove(
    array_append(router.upstream_gateway_issuers.retired_session_issuer_kids, router.upstream_gateway_issuers.session_issuer_kid),
    EXCLUDED.session_issuer_kid),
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

-- Deletes an issuer and its public keys, recording every session issuer it was
-- bound to in upstream_gateway_retired_session_issuers so sessions minted under
-- the binding stay rejected until they expire.
-- name: DeleteUpstreamGatewayIssuer :one
WITH deleted AS (
  DELETE FROM router.upstream_gateway_issuers
  WHERE issuer = @issuer
  RETURNING session_issuer_kid, retired_session_issuer_kids
), retired AS (
  INSERT INTO router.upstream_gateway_retired_session_issuers (session_issuer_kid)
  SELECT DISTINCT kid
  FROM deleted, unnest(array_append(deleted.retired_session_issuer_kids, deleted.session_issuer_kid)) AS kid
  ON CONFLICT (session_issuer_kid) DO UPDATE SET retired_at = NOW()
)
SELECT COUNT(*) FROM deleted;

-- name: ListRetiredUpstreamGatewaySessionIssuerKIDs :many
SELECT session_issuer_kid
FROM router.upstream_gateway_retired_session_issuers
WHERE retired_at > @retired_after
ORDER BY session_issuer_kid;

-- Adds a public key to an issuer, reactivating it if it was revoked.
-- name: AddUpstreamGatewayPublicKey :execrows
INSERT INTO router.upstream_gateway_public_keys (issuer, kid, public_key_pem)
SELECT issuers.issuer, @kid, @public_key_pem
FROM router.upstream_gateway_issuers AS issuers
WHERE issuers.issuer = @issuer
ON CONFLICT (issuer, kid) DO UPDATE SET revoked_at = NULL;

-- name: MarkUpstreamGatewayPublicKeyRevoked :execrows
UPDATE router.upstream_gateway_public_keys
SET revoked_at = NOW()
WHERE issuer = @issuer AND kid = @kid AND revoked_at IS NULL;
