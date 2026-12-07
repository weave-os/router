package catalog

import (
	"testing"

	"weave-os/router/internal/providers"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPublishedLongContextSchedules(t *testing.T) {
	cases := []struct {
		model                 string
		provider              string
		promptTokens          int
		wantInput, wantOutput float64
	}{
		{"qwen/qwen3.7-max", providers.ProviderDeepInfra, 32_000, 2.50, 7.50},
		{"qwen/qwen3.7-max", providers.ProviderDeepInfra, 128_000, 5.00, 15.00},
		{"qwen/qwen3.7-max", providers.ProviderDeepInfra, 200_000, 6.25, 18.50},
		{"grok-4.7", providers.ProviderXAI, 200_000, 2.00, 6.00},
		{"grok-4.7", providers.ProviderXAI, 200_001, 4.00, 12.00},
		{"grok-4.5", providers.ProviderXAI, 300_000, 4.00, 12.00},
		{"gemini-3.1-pro-preview", providers.ProviderGoogle, 200_000, 2.00, 12.00},
		{"gemini-3.1-pro-preview", providers.ProviderGoogle, 200_001, 4.00, 18.00},
	}
	for _, tc := range cases {
		price, ok := PriceFor(tc.provider, tc.model)
		require.True(t, ok, tc.model)
		got := price.ForInputTokens(tc.promptTokens)
		assert.InDelta(t, tc.wantInput, got.InputUSDPer1M, 1e-9, "%s at %d", tc.model, tc.promptTokens)
		assert.InDelta(t, tc.wantOutput, got.OutputUSDPer1M, 1e-9, "%s at %d", tc.model, tc.promptTokens)
	}
}
