-- name: GetSessionSubscriptionHold :one
SELECT held_until, strikes
FROM router.session_subscription_holds
WHERE owner = @owner::bytea AND pool = @pool::varchar;

-- name: UpsertSessionSubscriptionHold :exec
INSERT INTO router.session_subscription_holds (owner, pool, held_until, strikes, updated_at)
VALUES (@owner::bytea, @pool::varchar, @held_until::timestamptz, @strikes::integer, CURRENT_TIMESTAMP)
ON CONFLICT (owner, pool) DO UPDATE SET
  held_until = EXCLUDED.held_until,
  strikes = EXCLUDED.strikes,
  updated_at = CURRENT_TIMESTAMP;

-- name: DeleteSessionSubscriptionHold :execrows
DELETE FROM router.session_subscription_holds
WHERE owner = @owner::bytea AND pool = @pool::varchar;

-- Keep expired rows for 1 hour so adaptive strike escalation survives across
-- turns after a hold expires, then sweep stale rows.
-- name: SweepExpiredSessionSubscriptionHolds :exec
DELETE FROM router.session_subscription_holds
WHERE held_until <= CURRENT_TIMESTAMP - INTERVAL '1 hour';
