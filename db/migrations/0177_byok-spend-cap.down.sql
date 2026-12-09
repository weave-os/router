BEGIN;

-- Roll the serving binary back before running this: admission selects both
-- columns on every API-key request, so dropping them under the running binary
-- fails key lookups. The drop also discards every key's BYOK cap and lifetime
-- BYOK spend counter; re-applying the up migration resets them to NULL and 0.
ALTER TABLE router.model_router_api_keys
    DROP COLUMN byok_spent_usd_micros,
    DROP COLUMN byok_spend_cap_usd_micros;

COMMIT;
