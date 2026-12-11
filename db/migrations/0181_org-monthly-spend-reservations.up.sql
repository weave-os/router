BEGIN;

-- In-flight reservations against the org's month-bucketed spend counter. The
-- org monthly cap (migration 0037) is a "hard cap" on total inference spend per
-- UTC month, but the admission gate is a check-then-act: it reads
-- spent_usd_micros before dispatch while the debit lands post-response. With no
-- serialization, N concurrent requests all read the same pre-debit total, all
-- pass, and all debit, so total spend can overshoot the cap by N x a request's
-- cost -- unbounded in concurrency.
--
-- reserved_usd_micros holds the sum of the per-request cost bounds currently in
-- flight. Admission atomically claims min(bound, remaining headroom) only while
-- headroom is left:
--     claimed = min(bound, limit - spent_usd_micros - reserved_usd_micros)
-- so concurrent admissions serialize on the row and cannot all pass, and
-- spent_usd_micros + reserved_usd_micros <= limit holds at every admission.
--
-- Settlement (the existing debit) adds the turn's actual cost to
-- spent_usd_micros but does NOT touch reserved_usd_micros. The claim is moved
-- back out by a separate statement, ReleaseOrgMonthlySpendReservation, run from
-- the cap middleware after the turn completes; it returns the hold to the month
-- that granted it. There is no sweeper for this column: a request that never
-- releases (a crash that skips the deferred release) leaves its hold on that
-- month's row, which is reclaimed when the UTC month rolls over and the row is
-- no longer read.
--
-- Not a constraint on spent_usd_micros itself: a settled turn may still push
-- spent over the cap by at most one request's actual cost (the bound limits
-- in-flight cost, not the post-hoc settle). That is the bounded residual the
-- cap can offer without a pre-dispatch cost oracle.
ALTER TABLE router.organization_monthly_spend
    ADD COLUMN reserved_usd_micros BIGINT NOT NULL DEFAULT 0 CHECK (reserved_usd_micros >= 0);

COMMIT;
