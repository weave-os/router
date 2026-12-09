BEGIN;
-- An access_token seat stores a provider-issued bearer token in
-- refresh_token_ciphertext and is re-verified instead of OAuth-refreshed.
ALTER TABLE router.model_router_subscription_accounts
 ADD COLUMN credential_kind VARCHAR(16) NOT NULL DEFAULT 'oauth'
   CHECK (credential_kind IN ('oauth', 'access_token')),
 ADD COLUMN credential_expires_at TIMESTAMP;
COMMIT;
