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
-- flight. Admission atomically claims the whole bound while the headroom can
-- fund it, and refuses a claim that could only be funded by clamping into the
-- leftover when another reservation is outstanding:
--     remaining = limit - spent_usd_micros - reserved_usd_micros
--     admit only while remaining >= bound, or while no other hold is
--     outstanding (in which case the whole remaining headroom is claimable)
-- so concurrent admissions serialize on the row and cannot all pass, and
-- spent_usd_micros + reserved_usd_micros <= limit holds at every admission.
-- Refusing a partial claim matters because a burst of slivers would settle at
-- their real (larger) cost, stacking the overshoot instead of bounding it by
-- one request.
--
-- Settlement (the existing debit) adds the turn's actual cost to
-- spent_usd_micros but does NOT touch reserved_usd_micros. The claim is moved
-- back out by a separate statement, ReleaseOrgMonthlySpendReservation, run from
-- the cap middleware after the turn completes; it returns the hold to the month
-- that granted it.
--
-- The ledger row records one claim so a release can be matched to it. The
-- release is keyed by reservation_id: a second release of the same claim is a
-- no-op rather than subtracting another turn's hold. A claim that never
-- releases (a crash that skips the deferred release) stays in the ledger as an
-- open hold; the sweeper reclaims open holds older than the lease.
--
-- Not a constraint on spent_usd_micros itself: a settled turn may still push
-- spent over the cap by at most one request's actual cost (the bound limits
-- in-flight cost, not the post-hoc settle). That is the bounded residual the
-- cap can offer without a pre-dispatch cost oracle.
ALTER TABLE router.organization_monthly_spend
    ADD COLUMN reserved_usd_micros BIGINT NOT NULL DEFAULT 0 CHECK (reserved_usd_micros >= 0);

CREATE TABLE router.organization_monthly_spend_reservations (
    reservation_id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id VARCHAR(36) NOT NULL,
    month           DATE NOT NULL,
    amount_usd_micros BIGINT NOT NULL CHECK (amount_usd_micros > 0),
    claimed_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    released_at     TIMESTAMPTZ
);

CREATE INDEX organization_monthly_spend_reservations_open_idx
    ON router.organization_monthly_spend_reservations (organization_id, month)
    WHERE released_at IS NULL;

COMMIT;
