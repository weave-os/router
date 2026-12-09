BEGIN;
-- Without credential_kind an access-token seat would be sent to the OAuth
-- refresh endpoint, so it must be reconnected after a rollback.
UPDATE router.model_router_subscription_accounts
   SET enabled = FALSE, health_state = 'reconnect_required'
 WHERE credential_kind = 'access_token';
ALTER TABLE router.model_router_subscription_accounts
 DROP CONSTRAINT model_router_subscription_accounts_access_token_expiry,
 DROP COLUMN credential_expires_at,
 DROP COLUMN credential_kind;
COMMIT;
