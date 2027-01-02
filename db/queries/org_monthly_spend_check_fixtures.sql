-- The opt-in org-monthly-spend database check seeds and reads its own cap and
-- reservation rows through these queries, keeping the SQL behind the postgres
-- adapter (scripts hold no SQL).
-- name: CreateOrgMonthlySpendCheckCap :exec
INSERT INTO router.organization_spend_limits (organization_id, org_monthly_limit_usd_micros)
VALUES (@organization_id::varchar, @limit_usd_micros::bigint)
ON CONFLICT (organization_id)
DO UPDATE SET org_monthly_limit_usd_micros = EXCLUDED.org_monthly_limit_usd_micros;

-- Reads the reserved counter for the current UTC month; a missing row is zero.
-- name: GetOrgMonthlySpendCheckReserved :one
SELECT COALESCE(MAX(reserved_usd_micros), 0)::bigint AS reserved_usd_micros
FROM router.organization_monthly_spend
WHERE organization_id = @organization_id::varchar
  AND month = DATE_TRUNC('month', NOW() AT TIME ZONE 'utc')::date;

-- Removes the check's own cap and counter rows.
-- name: DeleteOrgMonthlySpendCheckFixture :exec
DELETE FROM router.organization_spend_limits WHERE organization_id = @organization_id::varchar;

-- name: DeleteOrgMonthlySpendCheckCounter :exec
DELETE FROM router.organization_monthly_spend WHERE organization_id = @organization_id::varchar;

-- Removes the check's own reservation ledger rows.
-- name: DeleteOrgMonthlySpendCheckReservations :exec
DELETE FROM router.organization_monthly_spend_reservations WHERE organization_id = @organization_id::varchar;

-- Ages a claim so the sweeper treats it as stranded.
-- name: MarkOrgMonthlySpendCheckReservationStale :exec
UPDATE router.organization_monthly_spend_reservations
SET claimed_at = NOW() - @age::interval
WHERE reservation_id = @reservation_id::uuid
  AND organization_id = @organization_id::varchar;

-- Backdates a release so the retention sweep treats the row as prunable.
-- name: MarkOrgMonthlySpendCheckReservationReleased :exec
UPDATE router.organization_monthly_spend_reservations
SET released_at = NOW() - @age::interval
WHERE reservation_id = @reservation_id::uuid
  AND organization_id = @organization_id::varchar;

-- Reports whether a specific ledger row still exists.
-- name: HasOrgMonthlySpendCheckReservation :one
SELECT EXISTS (
    SELECT 1 FROM router.organization_monthly_spend_reservations
    WHERE reservation_id = @reservation_id::uuid
      AND organization_id = @organization_id::varchar
) AS exists;
