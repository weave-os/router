BEGIN;

-- Roll back the serving binary first: it selects this column on every API-key
-- admission. Destructive: discards every converted key's retired subject, so
-- their pre-conversion session and force-model pins become unreachable again.
ALTER TABLE router.model_router_api_keys DROP COLUMN retired_credential_subject_id;

COMMIT;
