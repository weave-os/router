-- Records one org-monthly-spend admission decision at the gate. Best-effort:
-- the caller never fails the request on a write error. Capped orgs only, so an
-- uncapped org contributes nothing. month is the reservation's own bucket, not
-- NOW() at write time: the write is asynchronous, so a decision admitted just
-- before a UTC month rollover but persisted after it must stay in the month it
-- was decided in.
-- name: InsertOrgMonthlySpendDecision :exec
INSERT INTO router.org_monthly_spend_decisions (
    organization_id,
    installation_id,
    api_key_id,
    request_id,
    month,
    kind,
    bound_usd_micros,
    unit_usd_micros,
    spent_usd_micros,
    reserved_usd_micros,
    limit_usd_micros,
    headroom_usd_micros
) VALUES (
    @organization_id::varchar,
    sqlc.narg('installation_id')::uuid,
    sqlc.narg('api_key_id')::uuid,
    @request_id::varchar,
    @month::date,
    @kind::varchar,
    @bound_usd_micros::bigint,
    @unit_usd_micros::bigint,
    @spent_usd_micros::bigint,
    @reserved_usd_micros::bigint,
    @limit_usd_micros::bigint,
    @headroom_usd_micros::bigint
);

-- Cursor-paginated read of the org's spend decisions for a half-open
-- [from_time, to_time) window. The caller advances to_time past the requested
-- end date so the whole final calendar day is included. Keyset on (created_at,
-- id) so pages are stable under concurrent inserts. The telemetry join attaches
-- the actual cost/tokens of an admitted turn, keyed on (installation_id,
-- request_id); a refused row (or one whose telemetry has not landed) has NULL
-- cost/token columns -- never a fabricated zero. span_type = 'router.upstream'
-- selects the same cost-bearing row the routing-decision export reads.
-- name: GetOrgMonthlySpendDecisions :many
SELECT
    d.id,
    d.organization_id,
    d.api_key_id,
    d.request_id,
    d.kind,
    d.month,
    d.bound_usd_micros,
    d.unit_usd_micros,
    d.spent_usd_micros,
    d.reserved_usd_micros,
    d.limit_usd_micros,
    d.headroom_usd_micros,
    d.created_at,
    t.decision_model,
    t.decision_provider,
    t.requested_model,
    t.estimated_input_tokens,
    t.input_tokens,
    t.output_tokens,
    t.actual_input_cost_usd,
    t.actual_output_cost_usd
FROM router.org_monthly_spend_decisions d
LEFT JOIN router.model_router_request_telemetry t
    ON t.installation_id = d.installation_id
    AND t.request_id = d.request_id
    AND t.span_type = 'router.upstream'
WHERE d.organization_id = @organization_id::varchar
  AND d.created_at >= @from_time::timestamptz
  AND d.created_at < @to_time::timestamptz
  AND (
      @after_time::timestamptz IS NULL
      OR d.created_at > @after_time::timestamptz
      OR (d.created_at = @after_time::timestamptz AND d.id > sqlc.narg('after_id')::uuid)
  )
ORDER BY d.created_at, d.id
LIMIT @row_limit::int;

-- Sweeps decision rows older than the retention cutoff.
-- name: DeleteOrgMonthlySpendDecisionsBefore :execrows
DELETE FROM router.org_monthly_spend_decisions
WHERE created_at < @cutoff::timestamptz;
