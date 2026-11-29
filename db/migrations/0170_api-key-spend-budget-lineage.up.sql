BEGIN;

-- A spend budget is anchored to the first credential row in a rotation lineage.
-- Historical rows remain present after soft deletion so post-response debits
-- from already-admitted requests can still resolve their shared budget owner.
-- Legacy credentials are backfilled as individual owners: the pre-lineage
-- schema did not retain parent/rotation links, so prior generations cannot be
-- safely grouped without guessing. Rotations after this migration share an owner.
ALTER TABLE router.model_router_api_keys
    ADD COLUMN spend_budget_id UUID;

UPDATE router.model_router_api_keys
SET spend_budget_id = id
WHERE spend_budget_id IS NULL;

ALTER TABLE router.model_router_api_keys
    ALTER COLUMN spend_budget_id SET NOT NULL;

-- Keep the owner in the same installation as each credential. Deleting an
-- installation or its owner removes the complete lineage.
ALTER TABLE router.model_router_api_keys
    ADD CONSTRAINT model_router_api_keys_id_installation_unique
        UNIQUE (id, installation_id);

ALTER TABLE router.model_router_api_keys
    ADD CONSTRAINT model_router_api_keys_spend_budget_same_installation_fk
        FOREIGN KEY (spend_budget_id, installation_id)
        REFERENCES router.model_router_api_keys (id, installation_id)
        ON DELETE CASCADE;

CREATE INDEX model_router_api_keys_spend_budget_id_idx
    ON router.model_router_api_keys (spend_budget_id);

COMMENT ON COLUMN router.model_router_api_keys.spend_budget_id IS
    'Stable spend/cap owner for an API-key rotation lineage; replacement keys retain the original owner so late debits cannot reset lifetime spend.';

COMMIT;
