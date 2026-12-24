BEGIN;

-- Narrowing the CHECK fails while TrustedRouter rows exist. Destructive by
-- necessity: the rolled-back schema has no legal representation for them.
-- Restores the 0172 allowlist.
DELETE FROM router.model_router_external_api_keys
WHERE provider = 'trustedrouter';

ALTER TABLE router.model_router_external_api_keys
  DROP CONSTRAINT model_router_external_api_keys_provider_check;

ALTER TABLE router.model_router_external_api_keys
  ADD CONSTRAINT model_router_external_api_keys_provider_check
  CHECK (provider IN (
    'anthropic','openai','google','openrouter','fireworks',
    'bedrock','makora','together','xai','anthropic_gateway','openai_gateway',
    'concentrate'
  ));

COMMIT;
