BEGIN;

-- One row per org-monthly-spend admission decision, written at the gate for
-- capped orgs only. This is the dataset an operator or offline job reads to
-- tune the admission gate's per-request cost bound (or to derive a better
-- estimate equation), rather than guessing.
--
-- Every decision is recorded, admitted or refused. Refused requests are never
-- served, so their real cost is never observed: the pre-dispatch counters
-- (bound/spent/reserved/headroom) are what make a refused row usable, since a
-- model can ask "under a different bound, would this have fit?". Admitted rows
-- additionally carry cost/tokens in the telemetry table, joined on request_id
-- at read time -- no second write on the settle path.
--
-- The counters describe the state the decision was made against, before this
-- request's own claim: bound_usd_micros is the request's estimated cost,
-- unit_usd_micros is the amount the claim actually reserved (0 on a refusal),
-- spent_usd_micros is the settled month-to-date spend, reserved_usd_micros is
-- the other holds outstanding, and headroom_usd_micros is
-- limit - spent - reserved. Keeping the estimate (bound) separate from the
-- reservation (unit) preserves what a refused request was worth estimating:
-- its claim is 0, so unit alone cannot answer "would a smaller bound fit?".
--
-- A refused row is censored, not a zero-cost turn, and missing telemetry is
-- left NULL rather than fabricated, so an offline consumer can tell an
-- unobserved cost from a genuinely free one. Because the write is best-effort
-- and dropped under saturation, the dataset is a sample, not a census.
-- A boot sweep deletes rows past the retention window
-- (DeleteOrgMonthlySpendDecisionsBefore).
CREATE TABLE router.org_monthly_spend_decisions (
    id                   UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id      VARCHAR(36) NOT NULL,
    installation_id      UUID,
    api_key_id           UUID,
    request_id           VARCHAR NOT NULL,
    month                DATE NOT NULL,
    kind                 VARCHAR(16) NOT NULL
                         CHECK (kind IN ('admitted', 'refused')),
    bound_usd_micros     BIGINT NOT NULL,
    unit_usd_micros      BIGINT NOT NULL,
    spent_usd_micros     BIGINT NOT NULL,
    reserved_usd_micros  BIGINT NOT NULL,
    limit_usd_micros     BIGINT,
    headroom_usd_micros  BIGINT NOT NULL,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Covers the export's keyset scan (org_id + created_at range) and the sweep by
-- age is served by the same (organization_id, created_at) prefix. No index on
-- (installation_id, request_id): nothing reads it, and it would tax the hot
-- admission write.
CREATE INDEX org_monthly_spend_decisions_org_created_idx
    ON router.org_monthly_spend_decisions (organization_id, created_at DESC);

COMMIT;
