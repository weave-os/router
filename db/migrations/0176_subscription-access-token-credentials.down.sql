BEGIN;
-- Without credential_kind an access-token seat's bearer token would be sent to
-- the OAuth refresh endpoint, so the token is destroyed and the seat must be
-- reconnected after a rollback.
UPDATE router.model_router_subscription_accounts
   SET enabled = FALSE, health_state = 'reconnect_required',
       refresh_token_ciphertext = ''::bytea,
       access_token_ciphertext = NULL, access_token_expires_at = NULL
 WHERE credential_kind = 'access_token';
ALTER TABLE router.model_router_subscription_accounts
 DROP CONSTRAINT model_router_subscription_accounts_access_token_expiry,
 DROP COLUMN credential_expires_at,
 DROP COLUMN credential_kind;
COMMIT;
