-- Upserts an end-user identity keyed on (installation_id, email), refreshing
-- last_seen_at on every hit. claude_account_uuid and display_name are
-- overwritten only when the new value is non-NULL so a request from a
-- non-Claude-Code client (or one that omits the X-Weave-User-Name header)
-- can't blank out fields populated by earlier requests. Returns the row so
-- the caller can stash user_id on the request context.
--
-- Merge path: when claude_account_uuid is non-NULL and a UUID-only orphan
-- already exists for this account (created by an earlier email-less request
-- via UpsertModelRouterUserByAccountUUID), we update that row's email +
-- display_name in place instead of inserting a new email-keyed row. Without
-- this, every installer upgrade that introduces X-Weave-User-Email creates
-- duplicate rows for the same human and the dashboard picker shows both.
-- The fallback INSERT keeps the original ON CONFLICT path so concurrent
-- email-bearing requests still collapse onto a single row.
--
-- Merge is gated on the absence of an existing email-keyed row for the same
-- (installation_id, email): if one already exists (created by an earlier
-- email-bearing request that didn't carry account_uuid), the orphan UPDATE
-- would collide with the partial unique index
-- model_router_users_installation_email_unique and fail the whole upsert
-- with SQLSTATE 23505. In that case we let the INSERT path take over so the
-- existing email-keyed row gets its claude_account_uuid backfilled via the
-- ON CONFLICT DO UPDATE clause; the orphan stays in place (dashboard surfaces
-- the email-keyed row, which is the canonical identity).
-- name: UpsertModelRouterUserByEmail :one
WITH merged AS (
    UPDATE router.model_router_users
    SET email        = @email::text,
        display_name = COALESCE(sqlc.narg('display_name')::text, display_name),
        last_seen_at = CURRENT_TIMESTAMP
    WHERE installation_id     = @installation_id::uuid
      AND claude_account_uuid = sqlc.narg('claude_account_uuid')::uuid
      AND email IS NULL
      AND deleted_at IS NULL
      AND NOT EXISTS (
          SELECT 1 FROM router.model_router_users
          WHERE installation_id = @installation_id::uuid
            AND email = @email::text
            AND deleted_at IS NULL
      )
    RETURNING *
),
inserted AS (
    INSERT INTO router.model_router_users (
        installation_id,
        email,
        claude_account_uuid,
        display_name
    )
    SELECT
        @installation_id::uuid,
        @email::text,
        sqlc.narg('claude_account_uuid')::uuid,
        sqlc.narg('display_name')::text
    WHERE NOT EXISTS (SELECT 1 FROM merged)
    ON CONFLICT (installation_id, email) WHERE deleted_at IS NULL DO UPDATE SET
        last_seen_at        = CURRENT_TIMESTAMP,
        claude_account_uuid = COALESCE(EXCLUDED.claude_account_uuid, router.model_router_users.claude_account_uuid),
        display_name        = COALESCE(EXCLUDED.display_name, router.model_router_users.display_name)
    RETURNING *
)
SELECT * FROM merged
UNION ALL
SELECT * FROM inserted;

-- Upserts an end-user identity keyed on (installation_id, claude_account_uuid)
-- for inbound requests that carry no email (optionally carrying the personal
-- API key's credential_subject_id).
--
-- Reuse order:
-- 1. Any existing active row for (installation_id, claude_account_uuid),
--    preferring an email-identified row, then a credential-subject row, then
--    oldest first_seen_at/id. Backfills credential_subject_id when NULL and no
--    other email-NULL active row owns that (installation_id, credential_subject_id).
-- 2. Otherwise, when credential_subject_id is provided, any existing active row
--    for (installation_id, credential_subject_id), backfilling claude_account_uuid
--    when NULL and safe with respect to model_router_users_installation_account_unique.
-- 3. Otherwise, insert a new email-NULL row with ON CONFLICT on
--    model_router_users_installation_account_unique for concurrency safety.
-- name: UpsertModelRouterUserByAccountUUID :one
WITH matched_account AS (
    SELECT id
    FROM router.model_router_users
    WHERE installation_id = @installation_id::uuid
      AND claude_account_uuid = @claude_account_uuid::uuid
      AND deleted_at IS NULL
    ORDER BY
        (email IS NOT NULL) DESC,
        (credential_subject_id IS NOT NULL) DESC,
        first_seen_at ASC,
        id ASC
    LIMIT 1
),
updated_account AS (
    UPDATE router.model_router_users target
    SET last_seen_at = CURRENT_TIMESTAMP,
        display_name = COALESCE(sqlc.narg('display_name')::text, target.display_name),
        credential_subject_id = CASE
            WHEN target.credential_subject_id IS NOT NULL THEN target.credential_subject_id
            WHEN sqlc.narg('credential_subject_id')::uuid IS NULL THEN NULL
            WHEN EXISTS (
                SELECT 1
                FROM router.model_router_users other
                WHERE other.installation_id = @installation_id::uuid
                  AND other.credential_subject_id = sqlc.narg('credential_subject_id')::uuid
                  AND other.email IS NULL
                  AND other.deleted_at IS NULL
                  AND other.id <> target.id
            ) THEN NULL
            ELSE sqlc.narg('credential_subject_id')::uuid
        END
    FROM matched_account
    WHERE target.id = matched_account.id
      AND target.deleted_at IS NULL
    RETURNING target.*
),
matched_subject AS (
    SELECT id
    FROM router.model_router_users
    WHERE NOT EXISTS (SELECT 1 FROM updated_account)
      AND sqlc.narg('credential_subject_id')::uuid IS NOT NULL
      AND installation_id = @installation_id::uuid
      AND credential_subject_id = sqlc.narg('credential_subject_id')::uuid
      AND deleted_at IS NULL
    ORDER BY
        (email IS NOT NULL) DESC,
        (claude_account_uuid IS NOT NULL) DESC,
        first_seen_at ASC,
        id ASC
    LIMIT 1
),
updated_subject AS (
    UPDATE router.model_router_users target
    SET last_seen_at = CURRENT_TIMESTAMP,
        display_name = COALESCE(sqlc.narg('display_name')::text, target.display_name),
        claude_account_uuid = CASE
            WHEN target.claude_account_uuid IS NOT NULL THEN target.claude_account_uuid
            WHEN target.email IS NULL AND EXISTS (
                SELECT 1
                FROM router.model_router_users other
                WHERE other.installation_id = @installation_id::uuid
                  AND other.claude_account_uuid = @claude_account_uuid::uuid
                  AND other.email IS NULL
                  AND other.deleted_at IS NULL
                  AND other.id <> target.id
            ) THEN NULL
            ELSE @claude_account_uuid::uuid
        END
    FROM matched_subject
    WHERE target.id = matched_subject.id
      AND target.deleted_at IS NULL
    RETURNING target.*
),
inserted AS (
    INSERT INTO router.model_router_users (
        installation_id,
        email,
        claude_account_uuid,
        credential_subject_id,
        display_name
    )
    SELECT
        @installation_id::uuid,
        NULL,
        @claude_account_uuid::uuid,
        CASE
            WHEN sqlc.narg('credential_subject_id')::uuid IS NULL THEN NULL
            WHEN EXISTS (
                SELECT 1
                FROM router.model_router_users other
                WHERE other.installation_id = @installation_id::uuid
                  AND other.credential_subject_id = sqlc.narg('credential_subject_id')::uuid
                  AND other.email IS NULL
                  AND other.deleted_at IS NULL
            ) THEN NULL
            ELSE sqlc.narg('credential_subject_id')::uuid
        END,
        sqlc.narg('display_name')::text
    WHERE NOT EXISTS (SELECT 1 FROM updated_account)
      AND NOT EXISTS (SELECT 1 FROM updated_subject)
    ON CONFLICT (installation_id, claude_account_uuid)
      WHERE email IS NULL AND claude_account_uuid IS NOT NULL AND deleted_at IS NULL
    DO UPDATE SET
        last_seen_at = CURRENT_TIMESTAMP,
        display_name = COALESCE(EXCLUDED.display_name, router.model_router_users.display_name),
        credential_subject_id = COALESCE(router.model_router_users.credential_subject_id, EXCLUDED.credential_subject_id)
    RETURNING *
)
SELECT * FROM updated_account
UNION ALL
SELECT * FROM updated_subject
UNION ALL
SELECT * FROM inserted;

-- Upserts the key owner's identity for a request authenticated by a personal
-- API key that carries no client-asserted identity (GitHub Copilot, Cursor,
-- raw API calls send neither X-Weave-User-Email nor Claude Code metadata).
-- Reuses any existing active row for (installation_id, credential_subject_id)
-- (including rows that already carry email or claude_account_uuid) before
-- falling back to INSERT ... ON CONFLICT on
-- model_router_users_installation_subject_unique (WHERE email IS NULL AND
-- claude_account_uuid IS NULL AND credential_subject_id IS NOT NULL).
-- name: UpsertModelRouterUserByCredentialSubject :one
WITH matched AS (
    SELECT id
    FROM router.model_router_users
    WHERE installation_id = @installation_id::uuid
      AND credential_subject_id = @credential_subject_id::uuid
      AND deleted_at IS NULL
    ORDER BY
        (email IS NOT NULL) DESC,
        (claude_account_uuid IS NOT NULL) DESC,
        first_seen_at ASC,
        id ASC
    LIMIT 1
),
updated AS (
    UPDATE router.model_router_users target
    SET last_seen_at = CURRENT_TIMESTAMP,
        display_name = COALESCE(sqlc.narg('display_name')::text, target.display_name)
    FROM matched
    WHERE target.id = matched.id
      AND target.deleted_at IS NULL
    RETURNING target.*
),
inserted AS (
    INSERT INTO router.model_router_users (
        installation_id,
        credential_subject_id,
        display_name
    )
    SELECT
        @installation_id::uuid,
        @credential_subject_id::uuid,
        sqlc.narg('display_name')::text
    WHERE NOT EXISTS (SELECT 1 FROM updated)
    ON CONFLICT (installation_id, credential_subject_id)
      WHERE email IS NULL AND claude_account_uuid IS NULL AND credential_subject_id IS NOT NULL AND deleted_at IS NULL
    DO UPDATE SET
        last_seen_at = CURRENT_TIMESTAMP,
        display_name = COALESCE(EXCLUDED.display_name, router.model_router_users.display_name)
    RETURNING *
)
SELECT * FROM updated
UNION ALL
SELECT * FROM inserted;

-- name: UpsertModelRouterUserByUnidentifiedKey :one
INSERT INTO router.model_router_users (
    installation_id,
    unidentified_api_key_id
)
VALUES (
    @installation_id::uuid,
    @shared_key_id::uuid
)
ON CONFLICT (installation_id, unidentified_api_key_id)
  WHERE email IS NULL AND claude_account_uuid IS NULL AND credential_subject_id IS NULL AND unidentified_api_key_id IS NOT NULL AND deleted_at IS NULL
DO UPDATE SET
    last_seen_at = CURRENT_TIMESTAMP
RETURNING *;

-- Single-row read by id; returns sql.ErrNoRows when missing or soft-deleted.
-- name: GetModelRouterUser :one
SELECT *
FROM router.model_router_users
WHERE id = @id::uuid
  AND deleted_at IS NULL;

-- Lists active users for an installation (admin / dashboard; not on the request path).
-- name: ListModelRouterUsersForInstallation :many
SELECT *
FROM router.model_router_users
WHERE installation_id = @installation_id::uuid
  AND deleted_at IS NULL
ORDER BY last_seen_at DESC;
