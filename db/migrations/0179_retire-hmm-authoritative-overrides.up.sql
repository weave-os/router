BEGIN;

UPDATE router.model_router_installations
SET flag_overrides = flag_overrides - ARRAY[
    'hmm_tool_result_hold',
    'authoritative_upgrade_gate',
    'authoritative_upgrade_policy',
    'authoritative_upgrade_votes',
    'authoritative_upgrade_sliding_threshold',
    'hmm_downgrade_hysteresis_shadow_turns',
    'authority_cache_shadow'
]::text[]
WHERE flag_overrides ?| ARRAY[
    'hmm_tool_result_hold',
    'authoritative_upgrade_gate',
    'authoritative_upgrade_policy',
    'authoritative_upgrade_votes',
    'authoritative_upgrade_sliding_threshold',
    'hmm_downgrade_hysteresis_shadow_turns',
    'authority_cache_shadow'
]::text[];

COMMIT;
