package proxy

import (
	"context"
	"maps"
	"slices"
	"testing"

	"weave-os/router/internal/dispatch"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/eligibility"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type translationMetricsRecorder struct {
	compatibility []struct {
		requirement, sourceFormat, targetFamily, mode string
		enforced                                      bool
	}
}

func (m *translationMetricsRecorder) RecordTranslationCompatibility(_ context.Context, requirement, sourceFormat, targetFamily, mode string, enforced bool) {
	m.compatibility = append(m.compatibility, struct {
		requirement, sourceFormat, targetFamily, mode string
		enforced                                      bool
	}{requirement, sourceFormat, targetFamily, mode, enforced})
}

func (*translationMetricsRecorder) RecordTranslationTransform(context.Context, string, string, string, string) {
}

func compatibilityService(mode TranslationCompatibilityMode) *Service {
	return &Service{strategyServing: hmmPorts(),
		engine: dispatch.NewEngine(dispatch.NewClients(map[string]providers.Client{
			providers.ProviderAnthropic: nil,
			providers.ProviderOpenAI:    nil,
			providers.ProviderGoogle:    nil,
		})),
		translationCompatibilityMode: mode,
	}
}

func TestTranslationPlan_NativeResponsesFiltersToOpenAIFamilyInShadow(t *testing.T) {
	svc := compatibilityService(TranslationCompatibilityShadow)
	plan := svc.planTranslation(router.Request{
		EnabledProviders: map[string]struct{}{
			providers.ProviderAnthropic: {},
			providers.ProviderOpenAI:    {},
		},
		TranslationRequirements: router.TranslationRequirements{
			SourceFormat: router.WireFormatOpenAI,
			Endpoint:     router.EndpointOpenAIResponses,
			CustomTools:  true,
			NativeOnly:   true,
		},
	})

	assert.Equal(t, map[string]struct{}{providers.ProviderOpenAI: {}}, plan.EnabledProviders)
	assert.Equal(t, providers.FamilyOpenAICompat, plan.TargetFamily)
	requireExclusion(t, plan, "native_wire_family_required", providers.ProviderAnthropic, true)
}

func TestTranslationPlan_GeminiIngressNeverOffersForeignFamily(t *testing.T) {
	svc := compatibilityService(TranslationCompatibilityShadow)
	plan := svc.planTranslation(router.Request{
		EnabledProviders: map[string]struct{}{
			providers.ProviderAnthropic: {},
			providers.ProviderGoogle:    {},
		},
		TranslationRequirements: router.TranslationRequirements{
			SourceFormat: router.WireFormatGemini,
			Endpoint:     router.EndpointGeminiGenerate,
		},
	})

	assert.Equal(t, map[string]struct{}{providers.ProviderGoogle: {}}, plan.EnabledProviders)
	requireExclusion(t, plan, "native_wire_family_required", providers.ProviderAnthropic, true)
}

func TestTranslationPlan_ImageConstraintShadowsBeforeEnforcement(t *testing.T) {
	req := router.Request{TranslationRequirements: router.TranslationRequirements{Images: true}}
	shadow := compatibilityService(TranslationCompatibilityShadow).planTranslation(req)
	enforce := compatibilityService(TranslationCompatibilityEnforce).planTranslation(req)

	assert.Empty(t, shadow.ExcludedModels, "shadow mode must preserve the pre-change candidate set")
	_, shadowReported := shadow.ExcludedModels["z-ai/glm-5"]
	assert.False(t, shadowReported)
	_, enforced := enforce.ExcludedModels["z-ai/glm-5"]
	assert.True(t, enforced, "known text-only models are hard excluded in enforce mode")
}

func TestTranslationPlan_CustomToolsExcludeUnsupportedModelsInEveryMode(t *testing.T) {
	// Codex code mode projects a freeform custom tool to {"input": string}.
	// MiMo v2.6 Pro returns {} for it and the committed stream fails, so the
	// exclusion holds even while the broader compatibility rollout is off.
	for _, mode := range []TranslationCompatibilityMode{
		TranslationCompatibilityOff,
		TranslationCompatibilityShadow,
		TranslationCompatibilityEnforce,
	} {
		t.Run(string(mode), func(t *testing.T) {
			plan := compatibilityService(mode).planTranslation(router.Request{
				TranslationRequirements: router.TranslationRequirements{
					SourceFormat:  router.WireFormatOpenAI,
					Endpoint:      router.EndpointOpenAIResponses,
					FunctionTools: true,
					CustomTools:   true,
				},
			})

			assert.Contains(t, plan.ExcludedModels, catalog.ModelMiMoV26Pro)
			assert.NotContains(t, plan.ExcludedModels, catalog.ModelMiMoV26Flash)
			requireModelExclusion(t, plan, "custom_tool_unsupported", catalog.ModelMiMoV26Pro, true)
		})
	}
}

func TestTranslationPlan_FunctionToolsKeepCustomToolUnsupportedModels(t *testing.T) {
	plan := compatibilityService(TranslationCompatibilityEnforce).planTranslation(router.Request{
		TranslationRequirements: router.TranslationRequirements{
			SourceFormat:  router.WireFormatOpenAI,
			Endpoint:      router.EndpointOpenAIResponses,
			FunctionTools: true,
		},
	})

	assert.NotContains(t, plan.ExcludedModels, catalog.ModelMiMoV26Pro)
}

func TestTranslationPlan_OffRestoresNativeFamilyEligibility(t *testing.T) {
	plan := compatibilityService(TranslationCompatibilityOff).planTranslation(router.Request{
		EnabledProviders: map[string]struct{}{
			providers.ProviderAnthropic: {},
			providers.ProviderOpenAI:    {},
		},
		TranslationRequirements: router.TranslationRequirements{
			SourceFormat: router.WireFormatOpenAI,
			Endpoint:     router.EndpointOpenAIResponses,
			NativeOnly:   true,
		},
	})

	assert.Equal(t, map[string]struct{}{
		providers.ProviderAnthropic: {},
		providers.ProviderOpenAI:    {},
	}, plan.EnabledProviders)
	requireExclusion(t, plan, "native_wire_family_required", providers.ProviderAnthropic, false)
}

func TestTranslationPlan_NativeResponsesRequireOpenAIResponsesAdapter(t *testing.T) {
	svc := compatibilityService(TranslationCompatibilityShadow)
	plan := svc.planTranslation(router.Request{
		EnabledProviders: map[string]struct{}{
			providers.ProviderOpenAI:     {},
			providers.ProviderOpenRouter: {},
		},
		TranslationRequirements: router.TranslationRequirements{
			SourceFormat: router.WireFormatOpenAI,
			Endpoint:     router.EndpointOpenAIResponses,
			NativeOnly:   true,
		},
	})

	assert.Equal(t, map[string]struct{}{providers.ProviderOpenAI: {}}, plan.EnabledProviders)
	requireExclusion(t, plan, "native_wire_family_required", providers.ProviderOpenRouter, true)
}

func TestTranslationPlan_BroadSemanticRequirementOnlyFiltersInEnforce(t *testing.T) {
	req := router.Request{
		EnabledProviders: map[string]struct{}{
			providers.ProviderAnthropic: {},
			providers.ProviderOpenAI:    {},
		},
		TranslationRequirements: router.TranslationRequirements{
			SourceFormat:       router.WireFormatAnthropic,
			Endpoint:           router.EndpointAnthropicMessages,
			PromptCacheControl: true,
		},
	}
	shadow := compatibilityService(TranslationCompatibilityShadow).planTranslation(req)
	enforce := compatibilityService(TranslationCompatibilityEnforce).planTranslation(req)

	assert.Equal(t, req.EnabledProviders, shadow.EnabledProviders)
	requireExclusion(t, shadow, "prompt_cache_control_native_required", providers.ProviderOpenAI, false)
	assert.Equal(t, map[string]struct{}{providers.ProviderAnthropic: {}}, enforce.EnabledProviders)
	requireExclusion(t, enforce, "prompt_cache_control_native_required", providers.ProviderOpenAI, true)
}

func TestTranslationPlan_NativeSearchAlwaysFiltersToSourceProvider(t *testing.T) {
	for _, mode := range []TranslationCompatibilityMode{
		TranslationCompatibilityOff,
		TranslationCompatibilityShadow,
		TranslationCompatibilityEnforce,
	} {
		t.Run(string(mode), func(t *testing.T) {
			plan := compatibilityService(mode).planTranslation(router.Request{
				EnabledProviders: map[string]struct{}{
					providers.ProviderAnthropic: {},
					providers.ProviderOpenAI:    {},
				},
				TranslationRequirements: router.TranslationRequirements{
					SourceFormat:      router.WireFormatAnthropic,
					Endpoint:          router.EndpointAnthropicMessages,
					CitationsOrSearch: true,
				},
			})

			assert.True(t, plan.Enforced)
			assert.Equal(t, map[string]struct{}{providers.ProviderAnthropic: {}}, plan.EnabledProviders)
			requireExclusion(t, plan, "citations_or_search_native_required", providers.ProviderOpenAI, true)
		})
	}
}

func TestTranslationPlan_DecisionOnlyKeepsEveryEnabledProvider(t *testing.T) {
	enabled := map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenAI: {}}
	req := router.Request{
		EnabledProviders: enabled,
		TranslationRequirements: router.TranslationRequirements{
			SourceFormat:      router.WireFormatAnthropic,
			Endpoint:          router.EndpointAnthropicMessages,
			CitationsOrSearch: true,
			CustomTools:       true,
		},
	}
	req.DecisionOnly = true

	plan := compatibilityService(TranslationCompatibilityEnforce).planTranslation(req)

	assert.Equal(t, enabled, plan.EnabledProviders)
	assert.False(t, plan.Unavailable)
	assert.Subset(t, slices.Collect(maps.Keys(plan.ExcludedModels)), slices.Collect(maps.Keys(catalog.CustomToolUnsupportedSet())))
}

func TestApplyTranslationPlan_CompatibleButUnavailable(t *testing.T) {
	svc := &Service{strategyServing: hmmPorts(),
		engine:                       dispatch.NewEngine(dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: nil})),
		translationCompatibilityMode: TranslationCompatibilityShadow,
	}
	_, err := svc.applyTranslationPlan(context.Background(), router.Request{
		EnabledProviders: map[string]struct{}{providers.ProviderAnthropic: {}},
		TranslationRequirements: router.TranslationRequirements{
			SourceFormat: router.WireFormatOpenAI,
			Endpoint:     router.EndpointOpenAIResponses,
			NativeOnly:   true,
		},
	})

	assert.ErrorIs(t, err, ErrTranslationCompatibleProviderUnavailable)
}

func TestApplyTranslationPlanRecordsCompatibilityMetrics(t *testing.T) {
	metrics := &translationMetricsRecorder{}
	svc := compatibilityService(TranslationCompatibilityShadow).WithTranslationMetrics(metrics)
	_, err := svc.applyTranslationPlan(context.Background(), router.Request{
		EnabledProviders: map[string]struct{}{
			providers.ProviderAnthropic: {},
			providers.ProviderOpenAI:    {},
		},
		TranslationRequirements: router.TranslationRequirements{
			SourceFormat:       router.WireFormatAnthropic,
			Endpoint:           router.EndpointAnthropicMessages,
			PromptCacheControl: true,
		},
	})
	require.NoError(t, err)
	require.Len(t, metrics.compatibility, 1)
	assert.Equal(t, struct {
		requirement, sourceFormat, targetFamily, mode string
		enforced                                      bool
	}{"prompt_cache_control_native_required", "anthropic_messages", "anthropic", "shadow", false}, metrics.compatibility[0])
}

func TestApplyTranslationPlanUsesInjectedTranslationMetrics(t *testing.T) {
	injectedMetrics := &translationMetricsRecorder{}
	svc := compatibilityService(TranslationCompatibilityShadow)
	svc.WithTranslationMetrics(injectedMetrics)

	_, err := svc.applyTranslationPlan(context.Background(), router.Request{
		EnabledProviders: map[string]struct{}{
			providers.ProviderAnthropic: {},
			providers.ProviderOpenAI:    {},
		},
		TranslationRequirements: router.TranslationRequirements{
			SourceFormat:       router.WireFormatAnthropic,
			Endpoint:           router.EndpointAnthropicMessages,
			PromptCacheControl: true,
		},
	})
	require.NoError(t, err)
	require.Len(t, injectedMetrics.compatibility, 1)
}

func TestApplyTranslationPlan_IntrinsicallyIncompatible(t *testing.T) {
	svc := compatibilityService(TranslationCompatibilityEnforce)
	_, err := svc.applyTranslationPlan(context.Background(), router.Request{
		TranslationRequirements: router.TranslationRequirements{NativeOnly: true},
	})

	assert.ErrorIs(t, err, ErrTranslationIntrinsicallyIncompatible)
}

func requireExclusion(t *testing.T, plan TranslationPlan, code, provider string, enforced bool) {
	t.Helper()
	for _, exclusion := range plan.Exclusions {
		if exclusion.Code == code && exclusion.Provider == provider {
			assert.Equal(t, enforced, exclusion.Enforced)
			return
		}
	}
	t.Fatalf("missing exclusion code=%q provider=%q in %#v", code, provider, plan.Exclusions)
}

func requireModelExclusion(t *testing.T, plan TranslationPlan, code, model string, enforced bool) {
	t.Helper()
	for _, exclusion := range plan.Exclusions {
		if exclusion.Code == code && exclusion.Model == model {
			assert.Equal(t, enforced, exclusion.Enforced)
			return
		}
	}
	t.Fatalf("missing exclusion code=%q model=%q in %#v", code, model, plan.Exclusions)
}

func nativeResponsesRequest(boundary eligibility.Boundary) router.Request {
	return router.Request{
		EnabledProviders: map[string]struct{}{
			providers.ProviderAnthropic: {},
			providers.ProviderOpenAI:    {},
			providers.ProviderGoogle:    {},
		},
		ProductEligibility: boundary,
		TranslationRequirements: router.TranslationRequirements{
			SourceFormat: router.WireFormatOpenAI,
			Endpoint:     router.EndpointOpenAIResponses,
			NativeOnly:   true,
		},
	}
}

func TestApplyTranslationPlan_NativeConstraintOutsidePlanBoundary(t *testing.T) {
	svc := compatibilityService(TranslationCompatibilityShadow)

	_, err := svc.applyTranslationPlan(context.Background(), nativeResponsesRequest(eligibility.MaxOpenSourceOnly))

	assert.ErrorIs(t, err, ErrTranslationExcludedByPlan)
	assert.NotErrorIs(t, err, ErrTranslationCompatibleProviderUnavailable)
}

func TestApplyTranslationPlan_NativeConstraintWithoutPlanBoundary(t *testing.T) {
	svc := compatibilityService(TranslationCompatibilityShadow)

	req, err := svc.applyTranslationPlan(context.Background(), nativeResponsesRequest(eligibility.Unrestricted()))

	require.NoError(t, err)
	assert.Equal(t, map[string]struct{}{providers.ProviderOpenAI: {}}, req.EnabledProviders)
}

func TestApplyTranslationPlan_PlanBoundaryWithoutNativeConstraint(t *testing.T) {
	svc := compatibilityService(TranslationCompatibilityShadow)
	req := nativeResponsesRequest(eligibility.MaxOpenSourceOnly)
	req.TranslationRequirements = router.TranslationRequirements{
		SourceFormat: router.WireFormatOpenAI,
		Endpoint:     router.EndpointOpenAIResponses,
	}

	_, err := svc.applyTranslationPlan(context.Background(), req)

	require.NoError(t, err)
}

func TestApplyTranslationPlan_NativeConstraintWithinRestrictedPlanBoundary(t *testing.T) {
	svc := compatibilityService(TranslationCompatibilityShadow)
	boundary := eligibility.New("test_closed_source_only", eligibility.SourceClosedSource)

	req, err := svc.applyTranslationPlan(context.Background(), nativeResponsesRequest(boundary))

	require.NoError(t, err)
	assert.Equal(t, map[string]struct{}{providers.ProviderOpenAI: {}}, req.EnabledProviders)
}

func TestApplyTranslationPlan_FreshHostedSearchOutsidePlanBoundary(t *testing.T) {
	svc := compatibilityService(TranslationCompatibilityShadow)
	req := nativeResponsesRequest(eligibility.MaxOpenSourceOnly)
	req.TranslationRequirements = router.TranslationRequirements{
		SourceFormat:      router.WireFormatOpenAI,
		Endpoint:          router.EndpointOpenAIResponses,
		CitationsOrSearch: true,
	}

	_, err := svc.applyTranslationPlan(context.Background(), req)

	assert.ErrorIs(t, err, ErrTranslationExcludedByPlan)
}

func TestApplyTranslationPlan_CustomBindingOnNarrowedProviderKeepsTurnServable(t *testing.T) {
	svc := compatibilityService(TranslationCompatibilityShadow)
	req := nativeResponsesRequest(eligibility.MaxOpenSourceOnly)
	req.CustomBindings = map[string][]string{catalog.ModelMiMoV26Flash: {providers.ProviderOpenAI}}

	_, err := svc.applyTranslationPlan(context.Background(), req)

	require.NoError(t, err)
}

func TestApplyTranslationPlan_UnrelatedCustomBindingStillNamesPlanBoundary(t *testing.T) {
	svc := compatibilityService(TranslationCompatibilityShadow)
	req := nativeResponsesRequest(eligibility.MaxOpenSourceOnly)
	req.CustomBindings = map[string][]string{catalog.ModelMiMoV26Flash: {providers.ProviderAnthropic}}

	_, err := svc.applyTranslationPlan(context.Background(), req)

	assert.ErrorIs(t, err, ErrTranslationExcludedByPlan)
}
