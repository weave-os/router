BEGIN;

-- The provider CHECK is an allowlist, so an Inference.net BYOK key is rejected
-- at INSERT without this.
ALTER TABLE router.model_router_external_api_keys
  DROP CONSTRAINT model_router_external_api_keys_provider_check;

ALTER TABLE router.model_router_external_api_keys
  ADD CONSTRAINT model_router_external_api_keys_provider_check
  CHECK (provider IN (
    'anthropic','openai','google','openrouter','fireworks',
    'bedrock','makora','together','xai','anthropic_gateway','openai_gateway',
    'concentrate','inferencenet'
  ));

COMMIT;
