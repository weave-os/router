BEGIN;

DROP INDEX router.organization_credit_ledger_idempotency_idx;

ALTER TABLE router.organization_credit_ledger
    DROP COLUMN idempotency_key;

COMMIT;
