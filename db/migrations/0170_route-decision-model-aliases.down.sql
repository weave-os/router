BEGIN;

ALTER TABLE router.model_router_installations
  DROP COLUMN route_decision_model_aliases;

COMMIT;
