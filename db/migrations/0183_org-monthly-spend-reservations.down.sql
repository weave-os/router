BEGIN;

-- Roll back the serving binary first: ReserveOrgMonthlySpend writes this column
-- on every org-capped paid request, and the cap middleware refuses the request
-- when that query errors. Destructive: discards in-flight reservation counters,
-- so holds still held by running requests are lost; re-applying 0183 restores
-- only the zero default.
ALTER TABLE router.organization_monthly_spend
    DROP COLUMN reserved_usd_micros;

DROP TABLE router.organization_monthly_spend_reservations;

COMMIT;
