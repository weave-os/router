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

	preferred := EnumerateBindingsPreferring("claude-haiku-4-5", openRouterOnly(), providers.ProviderOpenRouter)
	require.Len(t, preferred, 1)
	require.Equal(t, providers.ProviderOpenRouter, preferred[0].Provider)
	require.Equal(t, "anthropic/claude-haiku-4.5", preferred[0].UpstreamID)
}

func TestPreferredProviderOrdersPreferredBindingFirst(t *testing.T) {
	unpreferred := EnumerateBindingsPreferring("claude-haiku-4-5", anthropicAndOpenRouter(), "")
	require.Equal(t, providers.ProviderAnthropic, unpreferred[0].Provider)

	preferred := EnumerateBindingsPreferring("claude-haiku-4-5", anthropicAndOpenRouter(), providers.ProviderOpenRouter)
	require.Equal(t, providers.ProviderOpenRouter, preferred[0].Provider, "the preferred provider's binding must resolve before other reachable bindings")

	binding, ok := ResolveBindingForInstallation("claude-haiku-4-5", anthropicAndOpenRouter(), providers.ProviderOpenRouter)
	require.True(t, ok)
	require.Equal(t, providers.ProviderOpenRouter, binding.Provider)
}

func TestPreferredProviderDoesNotAdmitForceModelOnlyBindings(t *testing.T) {
	preferred := EnumerateBindingsPreferring(router.ModelGemini4Neon, openRouterOnly(), providers.ProviderOpenRouter)
	require.Empty(t, preferred, "force-only bindings stay force-only even under a provider preference")
}

func TestPreferredProviderAdmitsOverflowIntoForceServableWalk(t *testing.T) {
	m, ok := ByID("claude-haiku-4-5")
	require.True(t, ok)
	for _, b := range ForceServableBindings(m) {
		require.NotEqual(t, providers.ProviderOpenRouter, b.Provider)
	}
	found := false
	for _, b := range ForceServableBindingsPreferring(m, providers.ProviderOpenRouter) {
		if b.Provider == providers.ProviderOpenRouter {
			found = true
		}
	}
	require.True(t, found, "forced pins on a preferred provider must reach its overflow-only bindings")
}

func TestCustomBindingOutranksPreferenceButNotOntoForceOnlyProvider(t *testing.T) {
	available := map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenRouter: {}, "groq": {}}
	custom := map[string][]string{"claude-haiku-4-5": {"groq"}}
	binding, ok := ResolveBindingWithCustomPreferring("claude-haiku-4-5", available, custom, providers.ProviderOpenRouter)
	require.True(t, ok)
	require.Equal(t, "groq", binding.Provider, "an explicit custom binding outranks the preferred provider")

	enumerated := EnumerateBindingsWithCustomPreferring("claude-haiku-4-5", available, custom, providers.ProviderOpenRouter)
	require.NotEmpty(t, enumerated)
	require.Equal(t, "groq", enumerated[0].Provider, "serving enumeration leads with the same custom binding resolution returns")

	legacy := EnumerateBindingsWithCustomPreferring("claude-haiku-4-5", available, custom, "")
	require.NotEmpty(t, legacy)
	require.Equal(t, "groq", legacy[len(legacy)-1].Provider, "without a preference custom bindings keep the legacy trailing position")

	neon := map[string][]string{router.ModelGemini4Neon: {providers.ProviderOpenRouter}}
	_, ok = ResolveBindingWithCustomPreferring(router.ModelGemini4Neon, openRouterOnly(), neon, providers.ProviderOpenRouter)
	require.False(t, ok, "a custom alias onto a force-only provider does not resolve for unforced turns")
}

func TestUsablePlanOutranksPreferredProvider(t *testing.T) {
	claudePlan := map[string]struct{}{providers.ProviderAnthropic: {}}
	codexPlan := map[string]struct{}{providers.ProviderOpenAI: {}}
	for _, tc := range []struct {
		name  string
		model string
		plans map[string]struct{}
		want  string
	}{
		{name: "a model the plan covers drops the preference", model: "claude-haiku-4-5", plans: claudePlan, want: ""},
		{name: "a model outside the plan keeps the preference", model: ModelIDGemini31ProPreview.String(), plans: claudePlan, want: providers.ProviderOpenRouter},
		{name: "an exhausted or absent plan keeps the preference", model: "claude-haiku-4-5", want: providers.ProviderOpenRouter},
		{name: "a Codex-covered model drops the preference", model: "gpt-6-sol", plans: codexPlan, want: ""},
		{name: "an OpenAI model outside Codex keeps the preference", model: "gpt-4.1", plans: codexPlan, want: providers.ProviderOpenRouter},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, PreferredProviderFor(tc.model, providers.ProviderOpenRouter, tc.plans))
		})
	}

	binding, ok := ResolveBindingWithCustomPreferring("claude-haiku-4-5", anthropicAndOpenRouter(), nil, PreferredProviderFor("claude-haiku-4-5", providers.ProviderOpenRouter, claudePlan))
	require.True(t, ok)
	require.Equal(t, providers.ProviderAnthropic, binding.Provider, "the plan's provider resolves before the preferred provider")

	custom := map[string][]string{"claude-haiku-4-5": {"groq"}}
	available := map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenRouter: {}, "groq": {}}
	binding, ok = ResolveBindingWithCustomPreferring("claude-haiku-4-5", available, custom, PreferredProviderFor("claude-haiku-4-5", providers.ProviderOpenRouter, nil))
	require.True(t, ok)
	require.Equal(t, "groq", binding.Provider, "an explicit custom binding still outranks the preference once the plan cannot serve")

	require.Equal(t, providers.ProviderOpenRouter, PreferredProviderFor(router.ModelGemini4Neon, providers.ProviderOpenRouter, claudePlan))
	require.Empty(t, EnumerateBindingsPreferring(router.ModelGemini4Neon, openRouterOnly(), PreferredProviderFor(router.ModelGemini4Neon, providers.ProviderOpenRouter, claudePlan)), "force-only bindings stay force-only")
}
