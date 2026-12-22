BEGIN;

-- Compact /v1/route returns a model name the calling gateway dispatches on,
-- which can differ from the catalog id. The map is catalog model id -> the
-- name /v1/route returns, and its keys are the installation's complete
-- route-decision model list. NULL keeps the route_decision_models flag list
-- and returns catalog ids. Routing, pins, pricing and telemetry keep using the
-- catalog id; only the compact response is rewritten.
ALTER TABLE router.model_router_installations
  ADD COLUMN route_decision_model_aliases JSONB;

COMMENT ON COLUMN router.model_router_installations.route_decision_model_aliases IS 'Catalog model id -> model name compact /v1/route returns; keys are the route-decision model list; NULL means the route_decision_models flag list with catalog ids';

COMMIT;
