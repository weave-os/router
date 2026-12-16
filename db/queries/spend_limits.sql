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

-- Records one open claim in the reservation ledger and returns its id. The
-- ledger row is what makes a release idempotent: the release is keyed by this
-- id, so releasing the same claim twice subtracts once.
-- name: InsertOrgMonthlySpendReservation :one
INSERT INTO router.organization_monthly_spend_reservations (organization_id, month, amount_usd_micros)
VALUES (@organization_id::varchar, @month::date, @amount_micros::bigint)
RETURNING reservation_id;

-- Releases the exact amount claimed by ReserveOrgMonthlySpend, from the month
-- that granted it, and only for the reservation id being released. The id makes
-- the release idempotent: a second release of the same claim matches no row
-- and subtracts nothing, so it cannot free another turn's hold. The month
-- comes from the claim itself, so a turn admitted on the last day of a UTC
-- month returns its hold to that month, not the one that rolled over. GREATEST
-- clamps the counter at zero, which keeps the
-- CHECK (reserved_usd_micros >= 0) from firing if a release ever exceeds what
-- the row holds.
-- name: ReleaseOrgMonthlySpendReservation :one
WITH released AS (
    UPDATE router.organization_monthly_spend_reservations
    SET released_at = NOW()
    WHERE reservation_id = @reservation_id::uuid
      AND released_at IS NULL
    RETURNING organization_id, month, amount_usd_micros
)
UPDATE router.organization_monthly_spend spend
SET reserved_usd_micros = GREATEST(spend.reserved_usd_micros - released.amount_usd_micros, 0),
    updated_at = NOW()
FROM released
WHERE spend.organization_id = released.organization_id
  AND spend.month = released.month
RETURNING released.amount_usd_micros;

-- Reclaims holds whose claim was never released, for example because the
-- process died before the deferred release ran. A claim is reclaimed once it
-- is older than the lease, which the caller sets above the longest turn the
-- router serves: a turn that outlives the lease loses its hold early, so the
-- lease has to exceed the turn timeout. The amounts come from the ledger
-- rows and are summed per org and month, so the counter and the ledger cannot
-- drift apart. Returns the number of holds reclaimed.
-- name: SweepStaleOrgMonthlySpendReservations :one
WITH stale AS (
    SELECT reservation_id, organization_id, month, amount_usd_micros
    FROM router.organization_monthly_spend_reservations
    WHERE released_at IS NULL
      AND claimed_at < NOW() - @lease::interval
    FOR UPDATE SKIP LOCKED
    LIMIT @batch_size::int
),
marked AS (
    UPDATE router.organization_monthly_spend_reservations res
    SET released_at = NOW()
    FROM stale
    WHERE res.reservation_id = stale.reservation_id
      AND res.released_at IS NULL
    RETURNING stale.organization_id, stale.month, stale.amount_usd_micros
),
totals AS (
    SELECT organization_id, month, SUM(amount_usd_micros)::bigint AS amount_usd_micros
    FROM marked
    GROUP BY organization_id, month
),
reclaimed AS (
    UPDATE router.organization_monthly_spend spend
    SET reserved_usd_micros = GREATEST(spend.reserved_usd_micros - totals.amount_usd_micros, 0),
        updated_at = NOW()
    FROM totals
    WHERE spend.organization_id = totals.organization_id
      AND spend.month = totals.month
    RETURNING 1
)
SELECT COUNT(*)::bigint AS reclaimed_count FROM marked;

-- Removes released ledger rows older than the retention window. A release
-- keyed by a pruned reservation id matches no row and is already a no-op, so
-- pruning cannot free another turn's hold.
-- name: DeleteReleasedOrgMonthlySpendReservations :execrows
DELETE FROM router.organization_monthly_spend_reservations
WHERE released_at IS NOT NULL
  AND released_at < NOW() - @retention::interval;

-- name: CreateOrgMonthlySpendRowIfMissing :exec
INSERT INTO router.organization_monthly_spend (organization_id, month, spent_usd_micros, reserved_usd_micros, updated_at)
VALUES (@organization_id::varchar, DATE_TRUNC('month', NOW() AT TIME ZONE 'utc')::date, 0, 0, NOW())
ON CONFLICT (organization_id, month) DO NOTHING;

-- name: GetOrgMonthlySpendForUpdate :one
SELECT spent_usd_micros, reserved_usd_micros, month
FROM router.organization_monthly_spend
WHERE organization_id = @organization_id::varchar
  AND month = DATE_TRUNC('month', NOW() AT TIME ZONE 'utc')::date
FOR UPDATE;

-- name: AddOrgMonthlySpendReservation :exec
UPDATE router.organization_monthly_spend
SET reserved_usd_micros = reserved_usd_micros + @amount_micros::bigint,
    updated_at = NOW()
WHERE organization_id = @organization_id::varchar
  AND month = @month::date;

-- name: GetOrgMonthlyLimitValue :one
SELECT org_monthly_limit_usd_micros
FROM router.organization_spend_limits
WHERE organization_id = @organization_id::varchar;
