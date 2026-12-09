BEGIN;
ALTER TABLE router.model_router_subscription_accounts
 DROP COLUMN credential_expires_at,
 DROP COLUMN credential_kind;
COMMIT;
