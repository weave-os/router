BEGIN;

-- Per-installation preferred routing provider. When set, the provider's
-- catalog bindings become routable for the installation even when they are
-- marked subscription-overflow-only (the installation explicitly opted into
-- that provider as its serving path), and resolution prefers them over
-- other reachable bindings. Force-model-only bindings stay force-only.
-- Empty string means "no preference" -- the default.
ALTER TABLE router.model_router_installations
  ADD COLUMN preferred_provider TEXT NOT NULL DEFAULT '';

COMMIT;
