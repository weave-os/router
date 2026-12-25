BEGIN;

LOCK TABLE router.pending_inference_debits IN ACCESS EXCLUSIVE MODE;
DO $$
BEGIN
    PERFORM 1 FROM router.pending_inference_debits LIMIT 1;
    IF FOUND THEN
        RAISE EXCEPTION 'Drain pending inference debits before reverting migration 0182';
    END IF;
END $$;

DROP TABLE router.pending_inference_debits;

DROP INDEX router.organization_credit_ledger_idempotency_idx;

ALTER TABLE router.organization_credit_ledger
    DROP COLUMN idempotency_key;

COMMIT;
