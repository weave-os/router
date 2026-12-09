BEGIN;

-- Per-key lifetime BYOK spend cap, denominated in notional upstream cost.
-- The existing spend_cap_usd_micros (migration 0031) caps *charged* Weave
-- credit: a BYOK turn debits zero credit and, at the default zero fee rate,
-- bumps spent_usd_micros by nothing, so a key spending on the customer's own
-- provider key never trips that cap. byok_spent_usd_micros is a running
-- lifetime total of notional upstream cost bumped in the same transaction as
-- the org debit, so enforcement reads a single indexed row instead of summing
-- the ledger's notional shadow rows. A non-NULL byok_spend_cap_usd_micros
-- rejects the key once its BYOK notional spend reaches the cap; NULL means
-- uncapped (the default for every existing key).
ALTER TABLE router.model_router_api_keys
    ADD COLUMN byok_spend_cap_usd_micros BIGINT,
    ADD COLUMN byok_spent_usd_micros BIGINT NOT NULL DEFAULT 0;

COMMIT;
