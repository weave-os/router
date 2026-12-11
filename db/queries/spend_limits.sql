-- Reads the org's spend-limit configuration. Both limits are nullable:
-- NULL means that limit kind is not configured. No row means neither is.
-- name: GetOrgSpendLimits :one
SELECT user_monthly_limit_usd_micros, org_monthly_limit_usd_micros
FROM router.organization_spend_limits
WHERE organization_id = @organization_id::varchar;

-- Resolves a user's effective monthly limit, current-month spend, and this
-- month's approved one-off grants in one round trip for the request-path gate.
-- effective_limit_usd_micros is the per-user override when an override row
-- exists (its NULL means "explicitly uncapped"), otherwise the org-wide
-- default; has_override distinguishes the two NULL meanings. spent is 0 when
-- the user has no spend row this month. granted is 0 when no grant rows exist
-- for the current UTC month; grants from other months never count.
-- name: GetUserMonthlySpendAndLimit :one
SELECT
    (EXISTS (
        SELECT 1 FROM router.model_router_user_spend_limits ovr
        WHERE ovr.router_user_id = @router_user_id::uuid
    ))::boolean AS has_override,
    (SELECT ovr.monthly_limit_usd_micros
     FROM router.model_router_user_spend_limits ovr
     WHERE ovr.router_user_id = @router_user_id::uuid) AS override_limit_usd_micros,
    (SELECT lim.user_monthly_limit_usd_micros
     FROM router.organization_spend_limits lim
     WHERE lim.organization_id = @organization_id::varchar) AS org_default_limit_usd_micros,
    COALESCE((
        SELECT sp.spent_usd_micros
        FROM router.model_router_user_monthly_spend sp
        WHERE sp.router_user_id = @router_user_id::uuid
          AND sp.month = DATE_TRUNC('month', NOW() AT TIME ZONE 'utc')::date
    ), 0)::bigint AS spent_usd_micros,
    COALESCE((
        SELECT SUM(g.amount_usd_micros)
        FROM router.model_router_user_spend_grants g
        WHERE g.router_user_id = @router_user_id::uuid
          AND g.month = DATE_TRUNC('month', NOW() AT TIME ZONE 'utc')::date
    ), 0)::bigint AS granted_usd_micros;

-- Reads the org's month-to-date spend alongside its monthly cap for the
-- org-wide gate. Zero-spend months have no row; COALESCE keeps the read
-- total.
-- name: GetOrgMonthlySpendAndLimit :one
SELECT
    (SELECT lim.org_monthly_limit_usd_micros
     FROM router.organization_spend_limits lim
     WHERE lim.organization_id = @organization_id::varchar) AS org_limit_usd_micros,
    COALESCE((
        SELECT sp.spent_usd_micros
        FROM router.organization_monthly_spend sp
        WHERE sp.organization_id = @organization_id::varchar
          AND sp.month = DATE_TRUNC('month', NOW() AT TIME ZONE 'utc')::date
    ), 0)::bigint AS spent_usd_micros;

-- Releases the exact amount claimed by ReserveOrgMonthlySpend, from the month
-- that granted it. Takes the claimed amount and bucket so the release is exact
-- and month-correct: a turn admitted on the last day of a UTC month returns its
-- hold to that month, not the one that rolled over. Not idempotent: each call
-- subtracts @amount_micros, so each claim must be released exactly once. A
-- missing row is a no-op; GREATEST clamps the counter at zero, which keeps the
-- CHECK (reserved_usd_micros >= 0) from firing if a release ever exceeds what
-- the row holds.
-- name: ReleaseOrgMonthlySpendReservation :exec
UPDATE router.organization_monthly_spend
SET reserved_usd_micros = GREATEST(reserved_usd_micros - @amount_micros::bigint, 0),
    updated_at = NOW()
WHERE organization_id = @organization_id::varchar
  AND month = @bucket::date;

-- name: CreateOrgMonthlySpendRowIfMissing :exec
INSERT INTO router.organization_monthly_spend (organization_id, month, spent_usd_micros, reserved_usd_micros, updated_at)
VALUES (@organization_id::varchar, DATE_TRUNC('month', NOW() AT TIME ZONE 'utc')::date, 0, 0, NOW())
ON CONFLICT (organization_id, month) DO NOTHING;

-- name: GetOrgMonthlySpendForUpdate :one
SELECT spent_usd_micros, reserved_usd_micros
FROM router.organization_monthly_spend
WHERE organization_id = @organization_id::varchar
  AND month = DATE_TRUNC('month', NOW() AT TIME ZONE 'utc')::date
FOR UPDATE;

-- name: AddOrgMonthlySpendReservation :exec
UPDATE router.organization_monthly_spend
SET reserved_usd_micros = reserved_usd_micros + @amount_micros::bigint,
    updated_at = NOW()
WHERE organization_id = @organization_id::varchar
  AND month = DATE_TRUNC('month', NOW() AT TIME ZONE 'utc')::date;

-- name: GetOrgMonthlyLimitValue :one
SELECT org_monthly_limit_usd_micros
FROM router.organization_spend_limits
WHERE organization_id = @organization_id::varchar;
