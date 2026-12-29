BEGIN;

-- Billing retries must not double-charge a turn whose first debit committed
-- but reported an error (for example, the client deadline fired while the
-- transaction was still committing). Each billed turn supplies a stable
-- idempotency key; ledger rows written for that turn carry it, and the partial
-- unique index makes a retry a no-op instead of a second debit.
ALTER TABLE router.organization_credit_ledger
    ADD COLUMN idempotency_key VARCHAR;

CREATE UNIQUE INDEX organization_credit_ledger_idempotency_idx
    ON router.organization_credit_ledger (organization_id, idempotency_key, entry_type)
    WHERE idempotency_key IS NOT NULL;

CREATE TABLE router.pending_inference_debits (
    id BIGSERIAL PRIMARY KEY,
    organization_id VARCHAR NOT NULL,
    idempotency_key VARCHAR NOT NULL,
    debit JSONB NOT NULL,
    retry_at TIMESTAMPTZ NOT NULL DEFAULT NOW() + INTERVAL '30 seconds',
    UNIQUE (organization_id, idempotency_key)
);
CREATE INDEX pending_inference_debits_retry_idx
    ON router.pending_inference_debits (retry_at, id);

COMMIT;
