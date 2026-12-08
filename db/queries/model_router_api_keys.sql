-- Creates a router API key. scope decides what the credential can do:
-- 'routing' proxies inference (and can spend), 'analytics_read' is read-only,
-- 'session_issuer' stores the public_jwk that verifies rs_ session tokens.
-- name: CreateModelRouterAPIKey :one
INSERT INTO router.model_router_api_keys (
    installation_id,
    external_id,
    name,
    key_prefix,
    key_hash,
    key_suffix,
    created_by,
    scope,
    harness,
    public_jwk,
    attribution_kind,
    attribution_label
)
VALUES (
    @installation_id::uuid,
    @external_id::varchar,
    @name,
    @key_prefix::varchar,
    @key_hash::varchar,
    @key_suffix::varchar,
    @created_by,
    @scope::varchar,
    @harness,
    sqlc.narg(public_jwk)::jsonb,
    COALESCE(sqlc.narg(attribution_kind)::text, 'person'),
    sqlc.narg(attribution_label)::text
)
RETURNING *;

-- Hot-path auth lookup. Matches a token's SHA-256 hash to an active api key plus its
-- active installation in a single indexed JOIN. Returns sql.ErrNoRows when nothing
-- matches; the auth middleware maps that to a 401. Filters out soft-deleted rows on
-- both sides so a soft-deleted installation invalidates all its keys without per-key
-- updates.
-- name: GetActiveModelRouterAPIKeyWithInstallationByHash :one
SELECT sqlc.embed(k), sqlc.embed(i)
FROM router.model_router_api_keys k
INNER JOIN router.model_router_installations i ON i.id = k.installation_id
WHERE k.key_hash = @key_hash::varchar
  AND k.deleted_at IS NULL
  AND i.deleted_at IS NULL;

-- Lists active keys for an installation (dashboard / CRUD; not on the request path).
-- name: ListModelRouterAPIKeysForInstallation :many
SELECT *
FROM router.model_router_api_keys
WHERE installation_id = @installation_id::uuid
  AND deleted_at IS NULL
ORDER BY created_at DESC;

-- Only one concurrent caller can make the first-use transition.
-- name: MarkModelRouterAPIKeyFirstUsed :execrows
UPDATE router.model_router_api_keys
SET last_used_at = NOW()
WHERE id = @id::uuid
  AND deleted_at IS NULL
  AND last_used_at IS NULL;

-- Coalesce subsequent usage writes to at most one per minute per key.
-- name: RefreshModelRouterAPIKeyLastUsed :exec
UPDATE router.model_router_api_keys
SET last_used_at = NOW()
WHERE id = @id::uuid
  AND deleted_at IS NULL
  AND last_used_at < NOW() - INTERVAL '1 minute';

-- Atomically claims the one-time first routed prompt confirmation for a key.
-- Only one concurrent caller can observe 1 updated row.
-- name: ClaimModelRouterAPIKeyFirstRoutedPrompt :execrows
UPDATE router.model_router_api_keys
SET first_routed_prompt_at = NOW()
WHERE id = @id::uuid
  AND deleted_at IS NULL
  AND first_routed_prompt_at IS NULL;

-- Releases an undelivered first routed prompt claim so a subsequent successful turn can confirm.
-- name: ReleaseModelRouterAPIKeyFirstRoutedPrompt :exec
UPDATE router.model_router_api_keys
SET first_routed_prompt_at = NULL
WHERE id = @id::uuid
  AND deleted_at IS NULL;

-- Fresh per-request read of a key's lifetime spend cap and spend-to-date for
-- the spend-cap gate. Read straight from Postgres (not the auth cache) so a
-- hot cached key cannot overrun its cap within the cache TTL window — mirrors
-- the per-request balance read in WithBalanceCheck. Returns sql.ErrNoRows when
-- the key is missing/soft-deleted.
-- name: GetModelRouterAPIKeySpend :one
SELECT spend_cap_usd_micros, spent_usd_micros
FROM router.model_router_api_keys
WHERE id = @id::uuid
  AND deleted_at IS NULL;

-- Soft-deletes a router API key. Cross-tenant safe via installation_id
-- predicate. :execrows lets callers tell a 0-row no-op from a real transition.
-- name: SoftDeleteModelRouterAPIKey :execrows
UPDATE router.model_router_api_keys
SET deleted_at = NOW()
WHERE id = @id::uuid
  AND installation_id = @installation_id::uuid
  AND deleted_at IS NULL;

-- name: UpdateModelRouterAPIKeyAttribution :one
WITH previous AS (
    SELECT id, attribution_kind AS old_kind, attribution_label AS old_label
    FROM router.model_router_api_keys
    WHERE id = @id::uuid AND installation_id = @installation_id::uuid
      AND deleted_at IS NULL AND scope = 'routing'
    FOR UPDATE
)
UPDATE router.model_router_api_keys k
SET attribution_kind = @attribution_kind::text, attribution_label = sqlc.narg(attribution_label)::text
FROM previous
WHERE k.id = previous.id
RETURNING k.id, k.installation_id, k.external_id, k.name, k.key_prefix, k.key_hash, k.key_suffix, k.last_used_at, k.created_at, k.deleted_at, k.created_by, k.spend_cap_usd_micros, k.spent_usd_micros, k.scope, k.credential_subject_id, k.harness, k.shared_subscription_access, k.paid_fallback_on_subscription_refusal, k.public_jwk, k.retired_credential_subject_id, k.attribution_kind, k.attribution_label, previous.old_kind, previous.old_label;
