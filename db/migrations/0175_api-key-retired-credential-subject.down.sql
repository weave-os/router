BEGIN;

ALTER TABLE router.model_router_api_keys DROP COLUMN retired_credential_subject_id;

COMMIT;
