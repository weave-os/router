BEGIN;

ALTER TABLE router.model_router_api_keys
    ADD COLUMN attribution_kind text NOT NULL DEFAULT 'person'
        CHECK (attribution_kind IN ('person', 'pipeline', 'project')),
    ADD COLUMN attribution_label text,
    ADD CONSTRAINT api_key_attribution_label_check CHECK (
        (attribution_kind = 'person' AND attribution_label IS NULL)
        OR (attribution_kind <> 'person' AND attribution_label IS NOT NULL
            AND btrim(attribution_label) <> '' AND char_length(attribution_label) <= 64)
    );

COMMENT ON COLUMN router.model_router_api_keys.attribution_kind IS
    'Reporting attribution for a routing key; does not change billing or request identity.';
COMMENT ON COLUMN router.model_router_api_keys.attribution_label IS
    'Report bucket label for a pipeline or project. Current values apply to historical spend.';

COMMIT;
