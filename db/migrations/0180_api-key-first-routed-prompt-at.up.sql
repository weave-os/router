BEGIN;

ALTER TABLE router.model_router_api_keys ADD COLUMN first_routed_prompt_at TIMESTAMPTZ;

UPDATE router.model_router_api_keys
SET first_routed_prompt_at = last_used_at
WHERE last_used_at IS NOT NULL
  AND first_routed_prompt_at IS NULL
  AND scope = 'routing';

COMMIT;
