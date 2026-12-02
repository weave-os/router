-- Creates a router API key. scope decides what the credential can do:
-- 'routing' proxies inference (and can spend), 'analytics_read' is read-only,
-- 'session_issuer' stores the public_jwk that verifies rs_ session tokens.
-- name: CreateModelRouterAPIKey :one
INSERT INTO router.model_router_api_keys (
    id, spend_budget_id, installation_id, external_id, name,
    key_prefix, key_hash, key_suffix, created_by, scope, harness,
    spend_cap_usd_micros, public_jwk
)
VALUES (
    @id::uuid, @spend_budget_id::uuid, @installation_id::uuid,
    @external_id::varchar, @name, @key_prefix::varchar, @key_hash::varchar,
    @key_suffix::varchar, @created_by, @scope::varchar, @harness,
    sqlc.narg('spend_cap_usd_micros')::bigint, sqlc.narg(public_jwk)::jsonb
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

-- Resolve the credential to its stable budget owner. This deliberately also
-- accepts a soft-deleted request-key row: a request may have authenticated
-- before rotation and reach the spend-cap gate after revocation. New requests
-- are still rejected by the active-key authentication/admission checks.
-- name: GetModelRouterAPIKeySpend :one
SELECT budget.id AS spend_budget_id, budget.spend_cap_usd_micros, budget.spent_usd_micros
FROM router.model_router_api_keys AS request_key
JOIN router.model_router_api_keys AS budget
  ON budget.id = request_key.spend_budget_id
WHERE request_key.id = @id::uuid;

-- Soft-deletes a router API key. Cross-tenant safe via installation_id
-- predicate. :execrows lets callers tell a 0-row no-op from a real transition.
-- name: SoftDeleteModelRouterAPIKey :execrows
UPDATE router.model_router_api_keys
SET deleted_at = NOW()
WHERE id = @id::uuid
  AND installation_id = @installation_id::uuid
  AND deleted_at IS NULL;
