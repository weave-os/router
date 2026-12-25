package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/translate"
)

func TestGeminiCandidateCount_RejectsCrossFormatAttempt(t *testing.T) {
	env, err := translate.ParseGemini([]byte(`{"contents":[{"role":"user","parts":[{"text":"synthetic"}]}],"generationConfig":{"candidateCount":2}}`))
	require.NoError(t, err)
	for _, decision := range []router.Decision{
		{Provider: providers.ProviderGoogle, Model: "gemini-2.5-flash"},
		{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6"},
		{Provider: providers.ProviderOpenAI, Model: "gpt-5.5"},
	} {
		t.Run(decision.Provider, func(t *testing.T) {
			opts := translate.EmitOptions{TargetModel: decision.Model, Capabilities: router.Lookup(decision.Model)}
			native, err := env.PrepareGemini(http.Header{}, opts)
			require.NoError(t, err)
			rec := httptest.NewRecorder()
			target, err := geminiAttemptTargetFor(env, http.Header{}, opts, native, decision, rec)
			if decision.Provider == providers.ProviderGoogle {
				require.NoError(t, err)
				require.Equal(t, native.Body, target.prep.Body)
				return
			}
			require.ErrorContains(t, err, "candidateCount")
			require.Empty(t, rec.Body.Bytes())
		})
	}
}

func TestGeminiCandidateCount_EnforcesCompatibleProviders(t *testing.T) {
	env, err := translate.ParseGemini([]byte(`{"contents":[],"generationConfig":{"candidateCount":2}}`))
	require.NoError(t, err)
	req := env.TranslationRequirements(router.EndpointGeminiGenerate)
	req.CrossFormatEmit = true
	svc := compatibilityService(TranslationCompatibilityOff)
	plan := svc.planTranslation(router.Request{TranslationRequirements: req})
	require.Equal(t, map[string]struct{}{providers.ProviderGoogle: {}}, plan.EnabledProviders)
	requireExclusion(t, plan, "candidate_count_native_required", providers.ProviderAnthropic, true)
	requireExclusion(t, plan, "candidate_count_native_required", providers.ProviderOpenAI, true)
}

func TestGeminiCandidateCount_FiltersFallbackBindings(t *testing.T) {
	env, err := translate.ParseGemini([]byte(`{"contents":[],"generationConfig":{"candidateCount":2}}`))
	require.NoError(t, err)
	requirements := env.TranslationRequirements(router.EndpointGeminiGenerate)
	requirements.CrossFormatEmit = true
	svc := compatibilityService(TranslationCompatibilityOff)
	svc.ingress = ingress.New(0)
	checkTarget := geminiTargetCheck(svc, router.Request{TranslationRequirements: requirements})
	native := catalog.ProviderBinding{Provider: providers.ProviderGoogle}
	translated := catalog.ProviderBinding{Provider: providers.ProviderAnthropic}
	bindings := []catalog.ProviderBinding{native, translated}

	require.Equal(t, []catalog.ProviderBinding{native}, bindingsTheSurfaceAccepts(bindings, checkTarget))
	require.Equal(t, []catalog.ProviderBinding{native, translated}, bindings)
}

func TestGeminiCandidateCount_ReportsUnavailableWhenNativeBindingDisappears(t *testing.T) {
	env, err := translate.ParseGemini([]byte(`{"contents":[],"generationConfig":{"candidateCount":2}}`))
	require.NoError(t, err)
	requirements := env.TranslationRequirements(router.EndpointGeminiGenerate)
	requirements.CrossFormatEmit = true
	svc := compatibilityService(TranslationCompatibilityOff)
	svc.ingress = ingress.New(0)
	svc.credentials.KeyedProviders = map[string]struct{}{providers.ProviderAnthropic: {}}
	ctx := context.WithValue(t.Context(), SessionDisabledProvidersContextKey{}, []string{providers.ProviderGoogle})
	decision := router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-2.5-flash"}
	bindings, err := resolveGeminiDispatchBindings(ctx, svc, router.Request{TranslationRequirements: requirements}, decision)
	require.ErrorIs(t, err, ErrTranslationCompatibleProviderUnavailable)
	require.Empty(t, bindings)
}
