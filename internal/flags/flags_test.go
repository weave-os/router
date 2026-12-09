package flags_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"weave-os/router/internal/flags"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseOverridesValid(t *testing.T) {
	o, err := flags.ParseOverrides([]byte(`{
		"turn_signal_capture_enabled": false,
		"task_arm_experiment_treatment_pct": 25,
		"cyber_refusal_fallback_model": "claude-opus-5"
	}`))
	require.NoError(t, err)

	assert.False(t, o.Bools[flags.KeyTurnSignalCapture])
	assert.Equal(t, 25, o.Ints[flags.KeyTaskArmExperimentTreatmentPct])
	assert.Equal(t, "claude-opus-5", o.Strings[flags.KeyCyberRefusalFallback])
	assert.False(t, o.IsEmpty())
}

func TestAgreementShadowEpochValidation(t *testing.T) {
	for _, epoch := range []int{-1, 0, 1} {
		raw, err := json.Marshal(map[flags.Key]int{flags.KeyAgreementShadowEpoch: epoch})
		require.NoError(t, err)
		parsed, err := flags.ParseOverrides(raw)
		if epoch < 0 {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, epoch, parsed.Ints[flags.KeyAgreementShadowEpoch])
		}
	}
}

func TestParseOverridesEmptyIsNotAnError(t *testing.T) {
	for name, raw := range map[string][]byte{
		"nil":          nil,
		"empty":        {},
		"empty object": []byte(`{}`),
		"json null":    []byte(`null`),
	} {
		t.Run(name, func(t *testing.T) {
			o, err := flags.ParseOverrides(raw)
			require.NoError(t, err)
			assert.True(t, o.IsEmpty())
		})
	}
}

func TestParseOverridesRejectsBadPayloads(t *testing.T) {
	for name, raw := range map[string]string{
		// A typo'd key must not be silently dropped: a dropped override reads at
		// the call site as "the default applied".
		"unknown key":         `{"turn_signal_capture_enabld": true}`,
		"bool given a string": `{"turn_signal_capture_enabled": "true"}`,
		"bool given a number": `{"turn_signal_capture_enabled": 1}`,
		"int given a string":  `{"authoritative_upgrade_votes": "25"}`,
		"int given a float":   `{"authoritative_upgrade_votes": 2.5}`,
		"string given a bool": `{"cyber_refusal_fallback_model": true}`,
		"not an object":       `[1, 2, 3]`,
		"malformed json":      `{"turn_signal_capture_enabled":`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := flags.ParseOverrides([]byte(raw))
			require.Error(t, err)
		})
	}
}

func TestOverridesRoundTrip(t *testing.T) {
	original := []byte(`{"planner_enabled":false,"cyber_refusal_fallback_model":"claude-sonnet-5"}`)
	parsed, err := flags.ParseOverrides(original)
	require.NoError(t, err)

	encoded, err := json.Marshal(parsed)
	require.NoError(t, err)

	reparsed, err := flags.ParseOverrides(encoded)
	require.NoError(t, err)
	assert.Equal(t, parsed, reparsed)
}

func TestEmptyOverridesMarshalsToEmptyObject(t *testing.T) {
	encoded, err := json.Marshal(flags.Overrides{})
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(encoded))
}

func TestValidateOverridesRejectsWrongKindAndSemanticValues(t *testing.T) {
	for name, overrides := range map[string]flags.Overrides{
		"wrong typed map": {
			Ints: map[flags.Key]int{flags.KeyPlannerEnabled: 1},
		},
		"holdout above 100": {
			Ints: map[flags.Key]int{flags.KeyTaskArmExperimentTreatmentPct: 101},
		},
		"holdout below 0": {
			Ints: map[flags.Key]int{flags.KeyTaskArmExperimentTreatmentPct: -1},
		},
		"duplicate key across maps": {
			Bools: map[flags.Key]bool{flags.KeyPlannerEnabled: true},
			Ints:  map[flags.Key]int{flags.KeyPlannerEnabled: 1},
		},
		"empty fallback model": {
			Strings: map[flags.Key]string{flags.KeyCyberRefusalFallback: "  "},
		},
	} {
		t.Run(name, func(t *testing.T) {
			require.Error(t, flags.ValidateOverrides(overrides))
		})
	}
}

func TestValidateOverridesAcceptsTypedValues(t *testing.T) {
	o := flags.Overrides{
		Bools:   map[flags.Key]bool{flags.KeyTurnSignalCapture: true},
		Ints:    map[flags.Key]int{flags.KeyTaskArmExperimentTreatmentPct: 50},
		Strings: map[flags.Key]string{flags.KeyCyberRefusalFallback: "claude-opus-5"},
	}
	require.NoError(t, flags.ValidateOverrides(o))
}

func TestAccessorsFallBackToDeploymentDefault(t *testing.T) {
	// A bare context carries no overrides at all.
	assert.True(t, flags.BoolOr(context.Background(), flags.KeyPlannerEnabled, true))
	assert.False(t, flags.BoolOr(context.Background(), flags.KeyPlannerEnabled, false))
	assert.Equal(t, 10, flags.IntOr(context.Background(), flags.KeyAuthoritativeUpgradeVotes, 10))
	assert.Equal(t, "a", flags.StringOr(context.Background(), flags.KeyCyberRefusalFallback, "a"))

	// A context carrying *some* overrides still falls back for the others.
	ctx := flags.WithOverrides(context.Background(), flags.Overrides{
		Bools: map[flags.Key]bool{flags.KeyPlannerEnabled: false},
	})
	assert.False(t, flags.BoolOr(ctx, flags.KeyPlannerEnabled, true), "override should win")
	assert.True(t, flags.BoolOr(ctx, flags.KeySiblingFailover, true), "unset flag keeps its default")
	assert.Equal(t, 10, flags.IntOr(ctx, flags.KeyAuthoritativeUpgradeVotes, 10))
}

func TestOverrideWinsOverDeploymentDefaultInBothDirections(t *testing.T) {
	// The point of the mechanism: an org can turn a flag ON when the deployment
	// default is off, and OFF when the deployment default is on.
	on := flags.WithOverrides(context.Background(), flags.Overrides{
		Bools: map[flags.Key]bool{flags.KeyEffortEscalation: true},
	})
	assert.True(t, flags.BoolOr(on, flags.KeyEffortEscalation, false))

	off := flags.WithOverrides(context.Background(), flags.Overrides{
		Bools: map[flags.Key]bool{flags.KeyEffortEscalation: false},
	})
	assert.False(t, flags.BoolOr(off, flags.KeyEffortEscalation, true))
}

func TestWithOverridesIgnoresEmptySet(t *testing.T) {
	ctx := flags.WithOverrides(context.Background(), flags.Overrides{})
	_, ok := flags.OverridesFromContext(ctx)
	assert.False(t, ok, "an empty set should not be stashed at all")
}

func TestRegistryIsWellFormed(t *testing.T) {
	seenKeys := map[flags.Key]struct{}{}
	seenEnv := map[string]struct{}{}
	for _, def := range flags.Registry {
		assert.NotEmpty(t, def.Key, "every definition needs a key")
		assert.NotEmpty(t, def.Description, "flag %q needs a description for the admin UI", def.Key)
		assert.Contains(t,
			[]flags.Kind{flags.KindBool, flags.KindInt, flags.KindFloat, flags.KindString},
			def.Kind, "flag %q has an unsupported kind", def.Key)

		_, dupKey := seenKeys[def.Key]
		assert.False(t, dupKey, "duplicate flag key %q", def.Key)
		seenKeys[def.Key] = struct{}{}

		// Two flags sharing an env var would make the published deployment
		// default ambiguous in the admin UI.
		if def.EnvVar != "" {
			_, dupEnv := seenEnv[def.EnvVar]
			assert.False(t, dupEnv, "duplicate env var %q", def.EnvVar)
			seenEnv[def.EnvVar] = struct{}{}
		}

		def, ok := flags.Lookup(def.Key)
		require.True(t, ok, "flag %q must be resolvable via Lookup", def.Key)
	}
}

func TestLookupUnknownKey(t *testing.T) {
	_, ok := flags.Lookup(flags.Key("not_a_flag"))
	assert.False(t, ok)
}

func TestCCTaskToolsCrossVendorIsAnEnvBackedOverridableBoolean(t *testing.T) {
	def, ok := flags.Lookup(flags.KeyCCTaskToolsCrossVendor)
	require.True(t, ok)
	assert.Equal(t, flags.KindBool, def.Kind)
	assert.Equal(t, "ROUTER_CC_TASK_TOOLS_CROSSVENDOR", def.EnvVar)
	assert.True(t, def.OrgOverridable)

	overrides := flags.Overrides{Bools: map[flags.Key]bool{flags.KeyCCTaskToolsCrossVendor: true}}
	require.NoError(t, flags.ValidateOverrides(overrides))
}

func TestSubscriptionPlanAwareRoutingIsAnOrganizationOnlyBoolean(t *testing.T) {
	def, ok := flags.Lookup(flags.KeySubscriptionPlanAwareRouting)
	require.True(t, ok)
	assert.Equal(t, flags.KindBool, def.Kind)
	assert.True(t, def.OrgOverridable)
	assert.Empty(t, def.EnvVar)
	for _, enabled := range []bool{false, true} {
		overrides := flags.Overrides{Bools: map[flags.Key]bool{flags.KeySubscriptionPlanAwareRouting: enabled}}
		require.NoError(t, flags.ValidateOverrides(overrides))
		stored, err := json.Marshal(overrides)
		require.NoError(t, err)
		loaded, err := flags.ParseOverrides(stored)
		require.NoError(t, err)
		assert.Equal(t, overrides, loaded)
	}
}

func TestKeysIsSortedAcrossKinds(t *testing.T) {
	o, err := flags.ParseOverrides([]byte(`{
		"planner_enabled": true,
		"cyber_refusal_fallback_model": "x",
		"authoritative_upgrade_votes": 1
	}`))
	require.NoError(t, err)
	assert.Equal(t, []flags.Key{
		flags.KeyAuthoritativeUpgradeVotes,
		flags.KeyCyberRefusalFallback,
		flags.KeyPlannerEnabled,
	}, o.Keys())
}

func TestAuthoritativeDowngradeControlsAreOrgOverridable(t *testing.T) {
	gate, ok := flags.Lookup(flags.KeyAuthoritativeDowngradeGate)
	require.True(t, ok)
	assert.Equal(t, flags.KindBool, gate.Kind)
	assert.Equal(t, "ROUTER_HMM_DOWNGRADE_GATE", gate.EnvVar)
	assert.True(t, gate.OrgOverridable)

	hysteresis, ok := flags.Lookup(flags.KeyHMMDowngradeHysteresisTurns)
	require.True(t, ok)
	assert.Equal(t, flags.KindInt, hysteresis.Kind)
	assert.Equal(t, "ROUTER_HMM_DOWNGRADE_HYSTERESIS_TURNS", hysteresis.EnvVar)
	assert.True(t, hysteresis.OrgOverridable)

	shadow, ok := flags.Lookup(flags.KeyHMMDowngradeHysteresisShadowTurns)
	require.True(t, ok)
	assert.Equal(t, flags.KindInt, shadow.Kind)
	assert.Equal(t, "ROUTER_HMM_DOWNGRADE_HYSTERESIS_SHADOW_TURNS", shadow.EnvVar)
	assert.True(t, shadow.OrgOverridable)

	overrides := flags.Overrides{
		Bools: map[flags.Key]bool{flags.KeyAuthoritativeDowngradeGate: true},
		Ints: map[flags.Key]int{
			flags.KeyHMMDowngradeHysteresisTurns:       3,
			flags.KeyHMMDowngradeHysteresisShadowTurns: 0,
		},
	}
	require.NoError(t, flags.ValidateOverrides(overrides))
	ctx := flags.WithOverrides(context.Background(), overrides)
	assert.True(t, flags.BoolOr(ctx, flags.KeyAuthoritativeDowngradeGate, false))
	assert.Equal(t, 3, flags.IntOr(ctx, flags.KeyHMMDowngradeHysteresisTurns, 0))
	assert.Equal(t, 0, flags.IntOr(ctx, flags.KeyHMMDowngradeHysteresisShadowTurns, 2))
}

func TestRegistryVersionTracksRegistryMembership(t *testing.T) {
	const membershipAtVersion41 = "5cdb8d943e106523aeeb51e0362e6eef371872ed3ad6c9b46fc439611d427648"
	keys := make([]string, 0, len(flags.Registry))
	for _, def := range flags.Registry {
		keys = append(keys, string(def.Key))
	}
	sort.Strings(keys)
	digest := sha256.Sum256([]byte(strings.Join(keys, "\n")))
	require.Equal(t, 41, flags.RegistryVersion, "re-pin the membership digest for the new RegistryVersion")
	assert.Equal(t, membershipAtVersion41, hex.EncodeToString(digest[:]),
		"Registry membership changed: bump flags.RegistryVersion (currently %d) and re-pin this digest", flags.RegistryVersion)
}

func TestOverridesOverlayReplacesOnlyLayeredKeys(t *testing.T) {
	stored := flags.Overrides{
		Bools: map[flags.Key]bool{flags.KeyPlannerEnabled: true, flags.KeySiblingFailover: true},
		Ints:  map[flags.Key]int{flags.KeyAuthoritativeUpgradeVotes: 10},
	}
	layered := stored.Overlay(flags.Overrides{
		Bools:   map[flags.Key]bool{flags.KeyPlannerEnabled: false},
		Strings: map[flags.Key]string{flags.KeyEscalationActiveClassifier: "none"},
	})

	assert.Equal(t, map[flags.Key]bool{flags.KeyPlannerEnabled: false, flags.KeySiblingFailover: true}, layered.Bools)
	assert.Equal(t, map[flags.Key]int{flags.KeyAuthoritativeUpgradeVotes: 10}, layered.Ints)
	assert.Equal(t, map[flags.Key]string{flags.KeyEscalationActiveClassifier: "none"}, layered.Strings)
	assert.Nil(t, layered.Floats)
	assert.True(t, stored.Bools[flags.KeyPlannerEnabled], "overlay must not mutate the stored overrides")
}

func TestOverridesDigestIsContentAddressed(t *testing.T) {
	first, err := flags.ParseOverrides([]byte(`{"turn_signal_capture_enabled":false,"task_arm_experiment_treatment_pct":25}`))
	require.NoError(t, err)
	reordered, err := flags.ParseOverrides([]byte(`{"task_arm_experiment_treatment_pct":25,"turn_signal_capture_enabled":false}`))
	require.NoError(t, err)
	changed, err := flags.ParseOverrides([]byte(`{"turn_signal_capture_enabled":false,"task_arm_experiment_treatment_pct":30}`))
	require.NoError(t, err)

	digest := func(o flags.Overrides) string {
		t.Helper()
		value, err := o.Digest()
		require.NoError(t, err)
		return value
	}
	assert.Len(t, digest(first), 64)
	assert.Equal(t, digest(first), digest(reordered))
	assert.NotEqual(t, digest(first), digest(changed))
	assert.Empty(t, digest(flags.Overrides{}))
}

func TestStoredOverridesIgnoreTheRequestOverlay(t *testing.T) {
	stored, err := flags.ParseOverrides([]byte(`{"turn_signal_capture_enabled":false}`))
	require.NoError(t, err)
	requested, err := flags.ParseOverrides([]byte(`{"task_arm_experiment_treatment_pct":25}`))
	require.NoError(t, err)

	overlaid := flags.WithRequestOverlay(context.Background(), stored, stored.Overlay(requested))

	effective, found := flags.OverridesFromContext(overlaid)
	require.True(t, found)
	assert.Equal(t, 25, effective.Ints[flags.KeyTaskArmExperimentTreatmentPct], "serving reads the overlaid overrides")
	storedOverrides, found := flags.StoredOverridesFromContext(overlaid)
	require.True(t, found)
	assert.Equal(t, stored, storedOverrides, "telemetry reads only the installation's stored overrides")

	_, found = flags.StoredOverridesFromContext(flags.WithRequestOverlay(context.Background(), flags.Overrides{}, requested))
	assert.False(t, found, "an installation without stored overrides records none, whatever the caller overlays")

	storedOverrides, found = flags.StoredOverridesFromContext(flags.WithOverrides(context.Background(), stored))
	require.True(t, found)
	assert.Equal(t, stored, storedOverrides)
}

func TestRouteDecisionModelsOverride(t *testing.T) {
	assert.Nil(t, flags.RouteDecisionModelsFrom(context.Background()))
	configured := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionModels: " claude-opus-5-5, gpt-5 ,claude-opus-5-5"}}
	require.NoError(t, flags.ValidateOverrides(configured))
	assert.Equal(t, []string{"claude-opus-5-5", "gpt-5"}, flags.RouteDecisionModelsFrom(flags.WithOverrides(context.Background(), configured)))
	empty := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionModels: " , "}}
	assert.ErrorIs(t, flags.ValidateOverrides(empty), flags.ErrInvalidValue)
}

func TestRouteDecisionModelsAllRosterArmsMustBeListedAlone(t *testing.T) {
	alone := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionModels: " * "}}
	require.NoError(t, flags.ValidateOverrides(alone))
	models := flags.RouteDecisionModelsFrom(flags.WithOverrides(context.Background(), alone))
	assert.True(t, flags.RouteDecisionModelsSelectAllRosterArms(models))
	assert.False(t, flags.RouteDecisionModelsSelectAllRosterArms([]string{"claude-opus-5-5"}))
	assert.False(t, flags.RouteDecisionModelsSelectAllRosterArms(nil))
	mixed := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionModels: "*,claude-opus-5-5"}}
	assert.ErrorIs(t, flags.ValidateOverrides(mixed), flags.ErrInvalidValue)
}

func TestRouteDecisionModelsIgnoreTheRequestOverlay(t *testing.T) {
	stored := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionModels: "claude-opus-5-5"}}
	requested := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionModels: "gpt-5"}}
	ctx := flags.WithRequestOverlay(context.Background(), stored, stored.Overlay(requested))
	assert.Equal(t, []string{"claude-opus-5-5"}, flags.RouteDecisionModelsFrom(ctx))
	unset := flags.WithRequestOverlay(context.Background(), flags.Overrides{}, requested)
	assert.Nil(t, flags.RouteDecisionModelsFrom(unset))
}

func TestRouteDecisionFormatOverride(t *testing.T) {
	compact := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact)}}
	require.NoError(t, flags.ValidateOverrides(compact))
	assert.Equal(t, flags.RouteDecisionFormatCompact, flags.RouteDecisionFormatFrom(flags.WithOverrides(context.Background(), compact)))
	assert.Equal(t, flags.RouteDecisionFormatFull, flags.RouteDecisionFormatFrom(context.Background()))
	full := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatFull)}}
	assert.Equal(t, flags.RouteDecisionFormatFull, flags.RouteDecisionFormatFrom(flags.WithOverrides(context.Background(), full)))

	invalid := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: "tiny"}}
	require.ErrorIs(t, flags.ValidateOverrides(invalid), flags.ErrInvalidValue)
}
