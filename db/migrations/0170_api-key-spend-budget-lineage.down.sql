BEGIN;

-- Before removing lineage, materialize the shared budget on every remaining
-- key row so a rollback does not discard the cap or lifetime spend total.
UPDATE router.model_router_api_keys AS credential
SET spend_cap_usd_micros = budget.spend_cap_usd_micros,
    spent_usd_micros = budget.spent_usd_micros
FROM router.model_router_api_keys AS budget
WHERE credential.spend_budget_id = budget.id
  AND credential.id <> budget.id;

DROP INDEX router.model_router_api_keys_spend_budget_id_idx;
ALTER TABLE router.model_router_api_keys
    DROP CONSTRAINT model_router_api_keys_spend_budget_same_installation_fk,
    DROP CONSTRAINT model_router_api_keys_id_installation_unique,
    DROP COLUMN spend_budget_id;

COMMIT;
