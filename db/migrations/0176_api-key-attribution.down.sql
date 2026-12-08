BEGIN;

ALTER TABLE router.model_router_api_keys
    DROP CONSTRAINT api_key_attribution_label_check,
    DROP COLUMN attribution_label,
    DROP COLUMN attribution_kind;

COMMIT;
