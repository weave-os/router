package proxy

import (
	"context"
	"testing"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func restrictedToolCallersEnvelope(t *testing.T) *translate.RequestEnvelope {
	t.Helper()
	env, err := translate.ParseAnthropic([]byte(`{
		"model":"claude-sonnet-4-5","max_tokens":1024,
		"messages":[{"role":"user","content":"Look up the values in a program."}],
		"tools":[
			{"type":"code_execution_20260120","name":"code_execution"},
			{"name":"lookup","allowed_callers":["code_execution_20260120"],"input_schema":{"type":"object"}}
		]
	}`))
	require.NoError(t, err)
	return env
}

func TestTranslationPlan_RestrictedToolCallersSurviveSearchScoping(t *testing.T) {
	for _, mode := range []TranslationCompatibilityMode{
		TranslationCompatibilityOff,
		TranslationCompatibilityShadow,
		TranslationCompatibilityEnforce,
	} {
		t.Run(string(mode), func(t *testing.T) {
			svc := compatibilityService(mode)
			svc.ingress.ScopedSearchRequirement = true
			env := restrictedToolCallersEnvelope(t)
			requirements := env.TranslationRequirements(router.EndpointAnthropicMessages)
			require.True(t, requirements.CitationsOrSearch)
			requirements = svc.scopeSearchRequirement([sessionpin.SessionKeyLen]byte{1}, env, requirements)
			require.False(t, requirements.CitationsOrSearch)
			enabled := map[string]struct{}{
				providers.ProviderAnthropic: {},
				providers.ProviderOpenAI:    {},
				providers.ProviderGoogle:    {},
			}
			plan := svc.planTranslation(router.Request{EnabledProviders: enabled, TranslationRequirements: requirements})
			enforced := mode == TranslationCompatibilityEnforce
			if enforced {
				assert.Equal(t, map[string]struct{}{providers.ProviderAnthropic: {}}, plan.EnabledProviders)
			} else {
				assert.Equal(t, enabled, plan.EnabledProviders)
			}
			assert.False(t, plan.Unavailable)
			requireExclusion(t, plan, "restricted_tool_callers_native_required", providers.ProviderGoogle, enforced)
			requireExclusion(t, plan, "restricted_tool_callers_native_required", providers.ProviderOpenAI, enforced)
		})
	}
}

func TestApplyTranslationPlan_RestrictedToolCallersUnavailable(t *testing.T) {
	svc := compatibilityService(TranslationCompatibilityEnforce)
	svc.engine = dispatch.NewEngine(dispatch.NewClients(map[string]providers.Client{providers.ProviderGoogle: nil}))
	svc.ingress.ScopedSearchRequirement = true
	env := restrictedToolCallersEnvelope(t)
	requirements := svc.scopeSearchRequirement([sessionpin.SessionKeyLen]byte{1}, env,
		env.TranslationRequirements(router.EndpointAnthropicMessages))
	_, err := svc.applyTranslationPlan(context.Background(), router.Request{
		EnabledProviders: map[string]struct{}{providers.ProviderGoogle: {}}, TranslationRequirements: requirements,
	})
	assert.ErrorIs(t, err, ErrTranslationCompatibleProviderUnavailable)
}

func TestTranslationPlan_RestrictedToolCallersPreserveEmptyAllowlist(t *testing.T) {
	requirements := restrictedToolCallersEnvelope(t).TranslationRequirements(router.EndpointAnthropicMessages)
	requirements.CitationsOrSearch = false
	plan := compatibilityService(TranslationCompatibilityEnforce).planTranslation(router.Request{
		EnabledProviders: map[string]struct{}{}, TranslationRequirements: requirements,
	})
	assert.NotNil(t, plan.EnabledProviders)
	assert.Empty(t, plan.EnabledProviders)
	assert.True(t, plan.Unavailable)
}

func TestTranslationPlan_RestrictedToolCallersComposeWithNativeRequirements(t *testing.T) {
	requirements := restrictedToolCallersEnvelope(t).TranslationRequirements(router.EndpointAnthropicMessages)
	requirements.CitationsOrSearch = false
	requirements.NativeOnly = true
	requirements.StructuredOutput = true
	plan := compatibilityService(TranslationCompatibilityShadow).planTranslation(router.Request{
		EnabledProviders: map[string]struct{}{
			providers.ProviderAnthropic: {},
			providers.ProviderOpenAI:    {},
			providers.ProviderGoogle:    {},
		},
		TranslationRequirements: requirements,
	})
	assert.Equal(t, map[string]struct{}{providers.ProviderAnthropic: {}}, plan.EnabledProviders)
	assert.Equal(t, providers.FamilyAnthropic, plan.TargetFamily)
	requireExclusion(t, plan, "native_wire_family_required", providers.ProviderGoogle, true)
	requireExclusion(t, plan, "structured_output_native_required", providers.ProviderGoogle, true)
	requireExclusion(t, plan, "restricted_tool_callers_native_required", providers.ProviderGoogle, true)
}
