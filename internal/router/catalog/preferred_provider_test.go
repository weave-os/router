package catalog

import (
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/require"
)

func openRouterOnly() map[string]struct{} {
	return map[string]struct{}{providers.ProviderOpenRouter: {}}
}

func anthropicAndOpenRouter() map[string]struct{} {
	return map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenRouter: {}}
}

func TestPreferredProviderAdmitsOverflowOnlyBindings(t *testing.T) {
	require.Empty(t, EnumerateBindings("claude-haiku-4-5", openRouterOnly()), "overflow-only bindings must stay unroutable without a preference")

	preferred := EnumerateBindingsPreferring("claude-haiku-4-5", openRouterOnly(), Preference{Provider: providers.ProviderOpenRouter})
	require.Len(t, preferred, 1)
	require.Equal(t, providers.ProviderOpenRouter, preferred[0].Provider)
	require.Equal(t, "anthropic/claude-haiku-4.5", preferred[0].UpstreamID)
}

func TestPreferredProviderOrdersPreferredBindingFirst(t *testing.T) {
	unpreferred := EnumerateBindingsPreferring("claude-haiku-4-5", anthropicAndOpenRouter(), Preference{})
	require.Equal(t, providers.ProviderAnthropic, unpreferred[0].Provider)

	preferred := EnumerateBindingsPreferring("claude-haiku-4-5", anthropicAndOpenRouter(), Preference{Provider: providers.ProviderOpenRouter})
	require.Equal(t, providers.ProviderOpenRouter, preferred[0].Provider, "the preferred provider's binding must resolve before other reachable bindings")

	binding, ok := ResolveBindingForInstallation("claude-haiku-4-5", anthropicAndOpenRouter(), Preference{Provider: providers.ProviderOpenRouter})
	require.True(t, ok)
	require.Equal(t, providers.ProviderOpenRouter, binding.Provider)
}

func TestPreferredProviderDoesNotAdmitForceModelOnlyBindings(t *testing.T) {
	preferred := EnumerateBindingsPreferring(router.ModelGemini4Neon, openRouterOnly(), Preference{Provider: providers.ProviderOpenRouter})
	require.Empty(t, preferred, "force-only bindings stay force-only even under a provider preference")
}

func TestPreferredProviderAdmitsOverflowIntoForceServableWalk(t *testing.T) {
	m, ok := ByID("claude-haiku-4-5")
	require.True(t, ok)
	for _, b := range ForceServableBindings(m) {
		require.NotEqual(t, providers.ProviderOpenRouter, b.Provider)
	}
	found := false
	for _, b := range ForceServableBindingsPreferring(m, Preference{Provider: providers.ProviderOpenRouter}) {
		if b.Provider == providers.ProviderOpenRouter {
			found = true
		}
	}
	require.True(t, found, "forced pins on a preferred provider must reach its overflow-only bindings")
}

func TestCustomBindingOutranksPreferenceButNotOntoForceOnlyProvider(t *testing.T) {
	available := map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenRouter: {}, "groq": {}}
	custom := map[string][]string{"claude-haiku-4-5": {"groq"}}
	binding, ok := ResolveBindingWithCustomPreferring("claude-haiku-4-5", available, custom, Preference{Provider: providers.ProviderOpenRouter})
	require.True(t, ok)
	require.Equal(t, "groq", binding.Provider, "an explicit custom binding outranks the preferred provider")

	enumerated := EnumerateBindingsWithCustomPreferring("claude-haiku-4-5", available, custom, Preference{Provider: providers.ProviderOpenRouter})
	require.NotEmpty(t, enumerated)
	require.Equal(t, "groq", enumerated[0].Provider, "serving enumeration leads with the same custom binding resolution returns")

	legacy := EnumerateBindingsWithCustomPreferring("claude-haiku-4-5", available, custom, Preference{})
	require.NotEmpty(t, legacy)
	require.Equal(t, "groq", legacy[len(legacy)-1].Provider, "without a preference custom bindings keep the legacy trailing position")

	neon := map[string][]string{router.ModelGemini4Neon: {providers.ProviderOpenRouter}}
	_, ok = ResolveBindingWithCustomPreferring(router.ModelGemini4Neon, openRouterOnly(), neon, Preference{Provider: providers.ProviderOpenRouter})
	require.False(t, ok, "a custom alias onto a force-only provider does not resolve for unforced turns")
}

func TestUsablePlanOutranksPreferredProvider(t *testing.T) {
	claudePlan := map[string]struct{}{providers.ProviderAnthropic: {}}
	codexPlan := map[string]struct{}{providers.ProviderOpenAI: {}}
	for _, tc := range []struct {
		name         string
		model        string
		plans        map[string]struct{}
		planProvider string
	}{
		{name: "a model the plan covers keeps the preference behind the plan", model: "claude-haiku-4-5", plans: claudePlan, planProvider: providers.ProviderAnthropic},
		{name: "a model outside the plan keeps the preference", model: ModelIDGemini31ProPreview.String(), plans: claudePlan},
		{name: "an exhausted or absent plan keeps the preference", model: "claude-haiku-4-5"},
		{name: "a Codex-covered model keeps the preference behind the plan", model: "gpt-6-sol", plans: codexPlan, planProvider: providers.ProviderOpenAI},
		{name: "a Codex-fallback model keeps the preference behind the plan", model: "gpt-6-astra", plans: codexPlan, planProvider: providers.ProviderOpenAI},
		{name: "an OpenAI model outside Codex keeps the preference", model: "gpt-4.1", plans: codexPlan},
	} {
		t.Run(tc.name, func(t *testing.T) {
			preference := PreferredProviderFor(tc.model, providers.ProviderOpenRouter, tc.plans)
			require.Equal(t, providers.ProviderOpenRouter, preference.Provider)
			if tc.planProvider == "" {
				require.Empty(t, preference.plans)
				return
			}
			require.Equal(t, 0, preference.rank(tc.planProvider))
			require.Equal(t, 1, preference.rank(providers.ProviderOpenRouter))
		})
	}

	planFirst := PreferredProviderFor("claude-haiku-4-5", providers.ProviderOpenRouter, claudePlan)
	bindings := EnumerateBindingsPreferring("claude-haiku-4-5", anthropicAndOpenRouter(), planFirst)
	require.Len(t, bindings, 2, "the preferred overflow binding stays as the plan's fallback")
	require.Equal(t, providers.ProviderAnthropic, bindings[0].Provider)
	require.Equal(t, providers.ProviderOpenRouter, bindings[1].Provider)

	bindings = EnumerateBindingsPreferring("claude-haiku-4-5", openRouterOnly(), planFirst)
	require.Len(t, bindings, 1, "a plan provider that is unavailable for this request leaves the preferred provider routable")
	require.Equal(t, providers.ProviderOpenRouter, bindings[0].Provider)

	custom := map[string][]string{"claude-haiku-4-5": {"groq"}}
	available := map[string]struct{}{
		providers.ProviderAnthropic:  {},
		providers.ProviderOpenRouter: {},
		"groq":                       {},
	}
	binding, ok := ResolveBindingWithCustomPreferring("claude-haiku-4-5", available, custom, planFirst)
	require.True(t, ok)
	require.Equal(t, "groq", binding.Provider, "an explicit custom binding outranks the plan and the preference")

	neonPreference := PreferredProviderFor(router.ModelGemini4Neon, providers.ProviderOpenRouter, openRouterOnly())
	require.Empty(t, EnumerateBindingsPreferring(router.ModelGemini4Neon, openRouterOnly(), neonPreference), "a force-only binding is not a plan binding and stays force-only")
	require.Equal(t, 1, neonPreference.rank(providers.ProviderOpenRouter), "a force-only binding never ranks as the plan")
}
