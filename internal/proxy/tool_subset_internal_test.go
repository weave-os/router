package proxy

import (
	"context"
	"testing"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func toolSubsetEnvelope(t *testing.T, tools int) *translate.RequestEnvelope {
	t.Helper()
	allowed := `"allowed_tools":{"mode":"required","tools":[]}`
	switch tools {
	case 1:
		allowed = `"allowed_tools":{"mode":"required","tools":[{"type":"function","function":{"name":"lookup"}}]}`
	case 2:
		allowed = `"allowed_tools":{"mode":"required","tools":[{"type":"function","function":{"name":"lookup"}},{"type":"function","function":{"name":"search"}}]}`
	}
	env, err := translate.ParseOpenAI([]byte(`{
		"model":"gpt-5","messages":[{"role":"user","content":"Look up the values in a program."}],
		"tools":[
			{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}},
			{"type":"function","function":{"name":"search","parameters":{"type":"object"}}}
		],
		"tool_choice":{"type":"allowed_tools",` + allowed + `}
	}`))
	require.NoError(t, err)
	return env
}

func TestTranslationRequirements_ToolSubsetDetection(t *testing.T) {
	multi := toolSubsetEnvelope(t, 2).TranslationRequirements(router.EndpointOpenAIChat)
	assert.True(t, multi.ToolSubset)
	single := toolSubsetEnvelope(t, 1).TranslationRequirements(router.EndpointOpenAIChat)
	assert.True(t, single.ToolSubset, "a single allowed tool still triggers subset routing")
	empty := toolSubsetEnvelope(t, 0).TranslationRequirements(router.EndpointOpenAIChat)
	assert.False(t, empty.ToolSubset, "an empty allowed_tools list restricts nothing")
}

func TestTranslationPlan_ToolSubsetModes(t *testing.T) {
	for _, mode := range []TranslationCompatibilityMode{
		TranslationCompatibilityOff,
		TranslationCompatibilityShadow,
		TranslationCompatibilityEnforce,
	} {
		t.Run(string(mode), func(t *testing.T) {
			svc := compatibilityService(mode)
			requirements := toolSubsetEnvelope(t, 2).TranslationRequirements(router.EndpointOpenAIChat)
			enabled := map[string]struct{}{
				providers.ProviderAnthropic: {},
				providers.ProviderOpenAI:    {},
				providers.ProviderGoogle:    {},
			}
			plan := svc.planTranslation(router.Request{EnabledProviders: enabled, TranslationRequirements: requirements})
			enforced := mode == TranslationCompatibilityEnforce
			if enforced {
				assert.Equal(t, map[string]struct{}{providers.ProviderOpenAI: {}}, plan.EnabledProviders)
			} else {
				assert.Equal(t, enabled, plan.EnabledProviders)
			}
			assert.False(t, plan.Unavailable)
			requireExclusion(t, plan, "tool_subset_native_required", providers.ProviderAnthropic, enforced)
			requireExclusion(t, plan, "tool_subset_native_required", providers.ProviderGoogle, enforced)
		})
	}
}

func TestApplyTranslationPlan_ToolSubsetUnavailable(t *testing.T) {
	svc := compatibilityService(TranslationCompatibilityEnforce)
	svc.engine = dispatch.NewEngine(dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: nil}))
	requirements := toolSubsetEnvelope(t, 2).TranslationRequirements(router.EndpointOpenAIChat)
	_, err := svc.applyTranslationPlan(context.Background(), router.Request{
		EnabledProviders: map[string]struct{}{providers.ProviderAnthropic: {}}, TranslationRequirements: requirements,
	})
	assert.ErrorIs(t, err, ErrTranslationCompatibleProviderUnavailable)
}
