BEGIN;

-- Roll back the serving binary first: it selects this column on every API-key
-- admission. Destructive: discards every installation's preferred provider;
-- re-applying 0177 restores only the empty default.
ALTER TABLE router.model_router_installations
  DROP COLUMN preferred_provider;

COMMIT;
