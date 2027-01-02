package catalog

import (
	"testing"

	"weave-os/router/internal/providers"

	"github.com/stretchr/testify/require"
)

func TestScenepondRoutesGPT6Automatically(t *testing.T) {
	scenepond := map[string]struct{}{providers.ProviderScenepond: {}}
	targets := RoutingTargetSet(scenepond)
	for _, model := range []string{"gpt-6-luna", "gpt-6-sol", "gpt-6.1-sol", "gpt-6-astra"} {
		_, routable := targets[model]
		require.True(t, routable, model)
		binding, ok := ResolveBinding(model, scenepond)
		require.True(t, ok, model)
		require.Equal(t, providers.ProviderScenepond, binding.Provider, model)
		require.Equal(t, model, binding.UpstreamID, model)
		require.NotNil(t, binding.Price.LongContext, model)
	}
}

func TestScenepondRoutesDeepSeekAcrossBothSurfaces(t *testing.T) {
	cases := []struct {
		model      string
		upstreamID string
		input      float64
		output     float64
	}{
		{"deepseek/deepseek-v4-flash", "deepseek-flash", 0.198, 0.792},
		{"deepseek/deepseek-v4-pro", "deepseek-v4-pro", 0.8712, 2.6136},
	}
	for _, tc := range cases {
		for _, provider := range []string{providers.ProviderScenepond, providers.ProviderScenepondAnthropic} {
			only := map[string]struct{}{provider: {}}
			binding, ok := ResolveBinding(tc.model, only)
			require.True(t, ok, "%s via %s", tc.model, provider)
			require.Equal(t, provider, binding.Provider, tc.model)
			require.Equal(t, tc.upstreamID, binding.UpstreamID, tc.model)
			require.InDelta(t, tc.input, binding.Price.InputUSDPer1M, 1e-9, tc.model)
			require.InDelta(t, tc.output, binding.Price.OutputUSDPer1M, 1e-9, tc.model)
		}
	}
}
