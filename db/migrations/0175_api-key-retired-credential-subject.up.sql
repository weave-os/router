BEGIN;

-- The subject a personal key was issued to, kept when the key is converted to
-- a team key. Admission keeps serving the key's conversation state (release
-- bindings, session and force-model pins) under that subject so existing
-- conversations survive the conversion. It grants no access, enrollment or
-- funding: those follow credential_subject_id alone.
ALTER TABLE router.model_router_api_keys ADD COLUMN retired_credential_subject_id UUID;

COMMIT;
