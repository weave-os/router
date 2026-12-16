-- name: InsertDebitRecovery :exec
INSERT INTO router.pending_inference_debits (organization_id, idempotency_key, debit)
VALUES (@organization_id, @idempotency_key, @debit)
ON CONFLICT (organization_id, idempotency_key) DO NOTHING;

-- name: ClaimDebitRecovery :one
-- Commit the lease before attempting the debit. A crashed worker leaves the
-- frozen charge eligible for another worker after the lease expires.
UPDATE router.pending_inference_debits
SET retry_at = NOW() + INTERVAL '1 minute'
WHERE id = (
    SELECT candidate.id
    FROM router.pending_inference_debits AS candidate
    WHERE candidate.retry_at <= NOW()
    ORDER BY candidate.retry_at, candidate.id
    LIMIT 1 FOR UPDATE SKIP LOCKED
)
RETURNING id, debit;

-- name: DeleteDebitRecovery :exec
DELETE FROM router.pending_inference_debits WHERE id = @id;
