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
-- No row means the router user does not belong to the organization. Callers
-- must fail closed: reporting zero spend would silently disable the cap.
-- name: GetUserMonthlySpendAndLimit :one
WITH scoped_user AS (
    SELECT u.id AS router_user_id
    FROM router.model_router_users u
    JOIN router.model_router_installations i ON i.id = u.installation_id
    WHERE u.id = @router_user_id::uuid
      AND i.external_id = @organization_id::varchar
)
SELECT
    (EXISTS (
        SELECT 1 FROM router.model_router_user_spend_limits ovr
        WHERE ovr.router_user_id = su.router_user_id
    ))::boolean AS has_override,
    (SELECT ovr.monthly_limit_usd_micros
     FROM router.model_router_user_spend_limits ovr
     WHERE ovr.router_user_id = su.router_user_id) AS override_limit_usd_micros,
    (SELECT lim.user_monthly_limit_usd_micros
     FROM router.organization_spend_limits lim
     WHERE lim.organization_id = @organization_id::varchar) AS org_default_limit_usd_micros,
    COALESCE((
        SELECT sp.spent_usd_micros
        FROM router.model_router_user_monthly_spend sp
        WHERE sp.router_user_id = su.router_user_id
          AND sp.month = DATE_TRUNC('month', NOW() AT TIME ZONE 'utc')::date
    ), 0)::bigint AS spent_usd_micros,
    COALESCE((
        SELECT SUM(g.amount_usd_micros)
        FROM router.model_router_user_spend_grants g
        WHERE g.router_user_id = su.router_user_id
          AND g.month = DATE_TRUNC('month', NOW() AT TIME ZONE 'utc')::date
    ), 0)::bigint AS granted_usd_micros
FROM scoped_user su;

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
