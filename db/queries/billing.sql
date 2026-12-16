-- Returns the org's current prepaid balance in USD micros. NULL is mapped to
-- a no-row error so callers can detect missing balance rows and decide
-- explicitly whether 0 or "no row" is the right answer (the middleware
-- treats both as a 402 candidate).
-- name: GetOrgCreditBalance :one
SELECT balance_usd_micros
FROM router.organization_credit_balance
WHERE organization_id = @organization_id::varchar;

-- Reports whether the org currently has an active billing override
-- (free credits, internal account, enterprise trial). Returns the matching
-- row id when present so callers can distinguish "no override" from a real
-- failure path. Uses a one-shot existence query rather than fetching the
-- override body — middleware only needs the boolean.
-- name: GetActiveBillingOverride :one
SELECT EXISTS (
    SELECT 1
    FROM router.organization_billing_overrides
    WHERE organization_id = @organization_id::varchar
      AND (expires_at IS NULL OR expires_at > NOW())
)::boolean AS has_override;

-- Atomic debit: decrement the balance and append a matching ledger row in a
-- single statement. delta_usd_micros is the signed change on the inference row
-- (negative for an inference debit, zero for an override pass-through).
-- charged_usd_micros is the signed total the balance actually moves
-- (delta + fee), pre-combined by the caller. notional_cost_micros
-- is always the would-be charge, populated for both override and real
-- debits so we keep a shadow billing trail.
--
-- No `balance >= amount` guard: concurrent requests can both pass the
-- preflight balance check and both debit; both debits must be recorded
-- even if the resulting balance is briefly negative. The min-balance
-- threshold on the middleware bounds the typical dip.
--
-- Returns the post-debit balance so middleware/log lines can report the
-- new value without a follow-up read.
--
-- When api_key_id is supplied, the same statement also bumps that key's
-- lifetime spent_usd_micros by the charged magnitude (-charged: the real cost
-- on a debit, zero on an override/subscription pass-through), so per-key cap
-- enforcement reads a single up-to-date row. The key_spend CTE is
-- data-modifying, so Postgres runs it to completion even though the final
-- SELECT does not reference it; it no-ops when api_key_id is NULL.
-- When fee_usd_micros is non-zero, a second ledger row of fee_entry_type is
-- written in the same statement. BYOK turns use this: the inference row carries
-- notional upstream cost at delta 0 (the customer paid their own provider) and
-- the fee row holds Weave's platform charge. Both rows must land together or a
-- crash between them would serve inference with no fee, so they share one CTE.
-- name: DebitOrgCredits :one
-- Idempotency: the inference ledger row carries idempotency_key. A retry of a
-- turn whose first debit committed conflicts on the partial unique index and
-- inserts no row, so `updated` and every spend counter stay untouched. The
-- final SELECT reports balance_exists plus whether this statement admitted a
-- new debit; a losing retry sees debited=false and reads the committed
-- balance instead of charging again.
WITH locked_balance AS (
    SELECT balance_usd_micros
    FROM router.organization_credit_balance
    WHERE organization_id = @organization_id::varchar
    FOR UPDATE
),
ledger_balance AS (
    SELECT balance_usd_micros FROM locked_balance
    UNION ALL
    -- Subscription-only organizations may have no prepaid account. Record
    -- notional cost without creating a balance or admitting a fee.
    SELECT 0::bigint AS balance_usd_micros
    WHERE NOT EXISTS (SELECT 1 FROM locked_balance)
      AND @entry_type::varchar = 'inference'
      AND sqlc.narg('idempotency_key')::varchar IS NOT NULL
      AND @delta_usd_micros::bigint = 0
      AND @fee_usd_micros::bigint = 0
),
admitted AS (
    INSERT INTO router.organization_credit_ledger (
        organization_id,
        delta_usd_micros,
        notional_cost_micros,
        balance_after_micros,
        entry_type,
        router_request_id,
        router_model,
        idempotency_key
    )
    SELECT
        @organization_id::varchar,
        @delta_usd_micros::bigint,
        @notional_cost_micros::bigint,
        balance.balance_usd_micros + @delta_usd_micros::bigint,
        @entry_type::varchar,
        sqlc.narg('router_request_id')::varchar,
        sqlc.narg('router_model')::varchar,
        sqlc.narg('idempotency_key')::varchar
    FROM ledger_balance balance
    ON CONFLICT (organization_id, idempotency_key, entry_type)
        WHERE idempotency_key IS NOT NULL
        DO NOTHING
    RETURNING id
),
updated AS (
    UPDATE router.organization_credit_balance
    SET balance_usd_micros = balance_usd_micros + @charged_usd_micros::bigint,
        updated_at = NOW()
    WHERE organization_id = @organization_id::varchar
      AND EXISTS (SELECT 1 FROM admitted)
    RETURNING balance_usd_micros
),
fee_ledger AS (
    -- Weave's platform fee on a BYOK turn. No-ops when fee_usd_micros is 0,
    -- which is every non-BYOK turn. The fee row shares the turn's idempotency
    -- key but has its own entry_type, so it cannot collide with the inference
    -- row.
    INSERT INTO router.organization_credit_ledger (
        organization_id,
        delta_usd_micros,
        notional_cost_micros,
        balance_after_micros,
        entry_type,
        router_request_id,
        router_model,
        idempotency_key
    )
    SELECT
        @organization_id::varchar,
        @fee_usd_micros::bigint,
        0,
        updated.balance_usd_micros,
        @fee_entry_type::varchar,
        sqlc.narg('router_request_id')::varchar,
        sqlc.narg('router_model')::varchar,
        sqlc.narg('idempotency_key')::varchar
    FROM updated
    WHERE @fee_usd_micros::bigint <> 0
),
key_spend AS (
    -- charged_usd_micros is the signed total the balance moved (delta + fee),
    -- pre-combined in Go: sqlc's CTE rewriter only accepts a single param in
    -- this `SET x = x - @p` form, and an unqualified `spent_usd_micros` is
    -- ambiguous against the `updated` CTE. Negative on a real debit, so
    -- subtracting it adds the spend magnitude; zero on override/subscription
    -- pass-throughs leaves it flat. The BYOK fee is included, else a capped key
    -- would never trip its cap on BYOK traffic (delta 0, fee is the whole
    -- charge).
    -- Gated on `updated` producing a row: if the org balance row was missing
    -- (the debit no-ops and the app sees ErrBalanceRowMissing) we must NOT bump
    -- the key's lifetime spend, or a capped key could trip its cap with no
    -- matching ledger debit.
    UPDATE router.model_router_api_keys
    SET spent_usd_micros = spent_usd_micros - @charged_usd_micros::bigint
    WHERE id = sqlc.narg('api_key_id')::uuid
      AND EXISTS (SELECT 1 FROM updated)
),
delegated_spend AS (
    -- Per-session and per-task spend of a delegated session token, attributed
    -- to the issuer key that signed it. Same gate and sign convention as
    -- key_spend; no-ops for any other credential (both scope IDs NULL), and
    -- when the issuer key was deleted mid-request, so its FK cannot roll back
    -- a debit for inference already served.
    INSERT INTO router.delegated_token_spend (issuer_key_id, scope_kind, scope_id, spent_usd_micros, updated_at)
    SELECT sqlc.narg('api_key_id')::uuid, delegated.scope_kind, delegated.scope_id, -(@charged_usd_micros::bigint), NOW()
    FROM (
        VALUES
            ('session', sqlc.narg('delegated_session_id')::varchar),
            ('task', sqlc.narg('delegated_task_id')::varchar)
    ) AS delegated (scope_kind, scope_id)
    WHERE delegated.scope_id IS NOT NULL
      AND sqlc.narg('api_key_id')::uuid IS NOT NULL
      AND EXISTS (SELECT 1 FROM updated)
      AND EXISTS (
          SELECT 1 FROM router.model_router_api_keys
          WHERE id = sqlc.narg('api_key_id')::uuid
      )
    ON CONFLICT (issuer_key_id, scope_kind, scope_id) DO UPDATE
    SET spent_usd_micros = router.delegated_token_spend.spent_usd_micros + EXCLUDED.spent_usd_micros,
        updated_at = NOW()
),
user_month_spend AS (
    -- Month-bucketed per-engineer spend counter for monthly limit
    -- enforcement. Same gating and sign convention as key_spend; no-ops when
    -- the request carried no resolvable user identity (router_user_id NULL).
    -- Also no-ops when the user row no longer exists (stale cached id after a
    -- cascade delete mid-request) so a dangling FK can't roll back the debit
    -- after inference was already served.
    INSERT INTO router.model_router_user_monthly_spend (router_user_id, month, spent_usd_micros, updated_at)
    SELECT
        sqlc.narg('router_user_id')::uuid,
        DATE_TRUNC('month', COALESCE(sqlc.narg('served_at')::timestamptz, NOW()) AT TIME ZONE 'utc')::date,
        -(@charged_usd_micros::bigint),
        NOW()
    WHERE sqlc.narg('router_user_id')::uuid IS NOT NULL
      AND EXISTS (SELECT 1 FROM updated)
      AND EXISTS (
          SELECT 1 FROM router.model_router_users
          WHERE id = sqlc.narg('router_user_id')::uuid
      )
    ON CONFLICT (router_user_id, month) DO UPDATE
    SET spent_usd_micros = router.model_router_user_monthly_spend.spent_usd_micros + EXCLUDED.spent_usd_micros,
        updated_at = NOW()
),
org_month_spend AS (
    -- Month-bucketed org spend counter for the org-wide monthly cap.
    INSERT INTO router.organization_monthly_spend (organization_id, month, spent_usd_micros, updated_at)
    SELECT
        @organization_id::varchar,
        DATE_TRUNC('month', COALESCE(sqlc.narg('served_at')::timestamptz, NOW()) AT TIME ZONE 'utc')::date,
        -(@charged_usd_micros::bigint),
        NOW()
    WHERE EXISTS (SELECT 1 FROM updated)
    ON CONFLICT (organization_id, month) DO UPDATE
    SET spent_usd_micros = router.organization_monthly_spend.spent_usd_micros + EXCLUDED.spent_usd_micros,
        updated_at = NOW()
), settled AS (
    -- Commit acknowledgement with the debit. If an earlier attempt already
    -- won the key, its ledger entry also settles this pending retry.
    DELETE FROM router.pending_inference_debits
    WHERE organization_id = @organization_id::varchar
      AND idempotency_key = sqlc.narg('idempotency_key')::varchar
      AND @entry_type::varchar = 'inference'
      AND EXISTS (SELECT 1 FROM ledger_balance)
)
SELECT
    EXISTS (SELECT 1 FROM locked_balance) AS balance_exists,
    EXISTS (SELECT 1 FROM ledger_balance) AS eligible,
    EXISTS (SELECT 1 FROM admitted) AS debited,
    COALESCE((SELECT balance_usd_micros FROM updated), 0)::bigint AS updated_balance;

<<<<<<< HEAD
-- Returns true if every table the billing path touches exists in the router
-- schema. Used by the boot-time health check so a missing-migration state falls
-- back to BYOK-only instead of 500ing on every debit. Includes the
-- monthly-spend counters and the limit tables because debit-time limit checks
-- read them from the same path, and the override table because a prepaid debit
-- consults it. The idempotency column and index are checked separately by
-- postgres.BillingRepo.BillingIdempotencySchemaExists; a managed deployment
-- refuses to boot without them rather than serving billed turns it cannot debit.
-- The org monthly-spend reservation column and ledger are checked by the
-- reservation-aware boot path.
=======
-- Returns true if every table the billing debit path touches exists in the
-- router schema, plus the org monthly-spend reservation column and ledger
-- table (migration 0182) that the cap admission query reads. Used by the
-- router boot-time health check so a missing-migration state disables billing
-- rather than 500ing on every request. Includes the monthly-spend counter and
-- limit tables because DebitOrgCredits writes the counters in the same
-- statement as the debit, and the subscriber autopay config because prepaid
-- settlement reads it for the recharge-signal crossing check.
>>>>>>> d37c9b278 (fix(billing): bound the org monthly spend cap by claim identity and worst-case cost)
-- name: CheckBillingTablesExist :one
SELECT COALESCE((
    SELECT COUNT(*) FROM information_schema.tables
    WHERE table_schema = 'router'
      AND table_name IN (
        'organization_credit_balance',
        'organization_credit_ledger',
        'organization_billing_overrides',
        'model_router_user_monthly_spend',
        'organization_monthly_spend',
        'organization_monthly_spend_reservations',
        'organization_spend_limits',
        'model_router_user_spend_limits',
        'delegated_token_spend'
      )
<<<<<<< HEAD
) = 8 AND EXISTS (
=======
) = 10 AND EXISTS (
>>>>>>> d37c9b278 (fix(billing): bound the org monthly spend cap by claim identity and worst-case cost)
    SELECT 1 FROM information_schema.columns
    WHERE table_schema = 'router'
      AND table_name = 'organization_monthly_spend'
      AND column_name = 'reserved_usd_micros'
), false)::bool AS billing_tables_exist;

-- Fresh per-request read of a delegated session's and task's spend-to-date
-- for the delegated spend-cap gate. A missing row is zero spend.
-- name: GetDelegatedTokenSpend :one
SELECT
    COALESCE((
        SELECT spent_usd_micros FROM router.delegated_token_spend
        WHERE issuer_key_id = @issuer_key_id::uuid AND scope_kind = 'session' AND scope_id = @session_id::varchar
    ), 0)::bigint AS session_spent_usd_micros,
    COALESCE((
        SELECT spent_usd_micros FROM router.delegated_token_spend
        WHERE issuer_key_id = @issuer_key_id::uuid AND scope_kind = 'task' AND scope_id = @task_id::varchar
    ), 0)::bigint AS task_spent_usd_micros;
