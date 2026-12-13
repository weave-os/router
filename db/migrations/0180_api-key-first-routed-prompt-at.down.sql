BEGIN;

ALTER TABLE router.model_router_api_keys DROP COLUMN first_routed_prompt_at;

COMMIT;
