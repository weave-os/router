BEGIN;

-- One row per org-monthly-spend admission decision, written at the gate for
-- capped orgs only. This is the dataset an operator or offline job reads to
-- tune the admission gate's per-request cost bound (or to derive a better
-- estimate equation), rather than guessing.
--
-- Every decision is recorded, admitted or refused. Refused requests are never
-- served, so their real cost is never observed: the pre-dispatch counters
-- (spent/reserved/headroom/unit) are what make a refused row usable, since a
-- model can ask "under a different bound, would this have fit?". Admitted rows
-- additionally carry cost/tokens in the telemetry table, joined on request_id
-- at read time -- no second write on the settle path.
--
-- unit_usd_micros is the per-request bound the claim held (clamped to the
-- remaining headroom), and headroom_usd_micros is limit - spent - reserved at
-- decision time, the space that bound had to fit into. A boot sweep deletes
-- rows past the retention window (DeleteOrgMonthlySpendDecisionsBefore).
CREATE TABLE router.org_monthly_spend_decisions (
    id                   UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id      VARCHAR(36) NOT NULL,
    installation_id      UUID,
    api_key_id           UUID,
    request_id           VARCHAR NOT NULL,
    month                DATE NOT NULL,
    kind                 VARCHAR(16) NOT NULL
                         CHECK (kind IN ('admitted', 'refused')),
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
