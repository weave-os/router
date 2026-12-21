package catalog

import (
	"testing"

	"weave-os/router/internal/providers"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFastPriceFor_PublishedRatesInheritCacheMultiplier(t *testing.T) {
	fast, ok := FastPriceFor(providers.ProviderOpenAI, "gpt-5.6-luna")
	require.True(t, ok)
	assert.InDelta(t, 0.40, fast.InputUSDPer1M, 1e-9)
	assert.InDelta(t, 2.40, fast.OutputUSDPer1M, 1e-9)
	assert.InDelta(t, 1.25, fast.CacheWriteMultiplier, 1e-9)
	assert.InDelta(t, 0.10, fast.CacheReadMultiplier, 1e-9)
	require.NotNil(t, fast.LongContext)
	assert.InDelta(t, 0.80, fast.LongContext.InputUSDPer1M, 1e-9)
	assert.InDelta(t, 3.60, fast.LongContext.OutputUSDPer1M, 1e-9)

	opusFast, ok := FastPriceFor(providers.ProviderAnthropic, "claude-opus-5")
	require.True(t, ok)
	assert.Equal(t, Pricing{InputUSDPer1M: 10.00, OutputUSDPer1M: 50.00, CacheReadMultiplier: 0.10, USInferenceGeoMultiplier: USInferenceGeoMultiplier}, opusFast)
}

func TestFastPriceFor_BaseListPriceUnchanged(t *testing.T) {
	base, ok := PriceFor(providers.ProviderOpenAI, "gpt-5.6-luna")
	require.True(t, ok)
	assert.InDelta(t, 0.20, base.InputUSDPer1M, 1e-9)
	assert.InDelta(t, 1.20, base.OutputUSDPer1M, 1e-9)
	assert.InDelta(t, 1.25, base.CacheWriteMultiplier, 1e-9)
	assert.InDelta(t, 0.10, base.CacheReadMultiplier, 1e-9)
	require.NotNil(t, base.LongContext)
	assert.InDelta(t, 0.40, base.LongContext.InputUSDPer1M, 1e-9)
	assert.InDelta(t, 1.80, base.LongContext.OutputUSDPer1M, 1e-9)
	primary, ok := PrimaryPriceFor("gpt-5.6-luna")
	require.True(t, ok)
	assert.Equal(t, base, primary)
}

func TestFastPriceFor_NoFastTier(t *testing.T) {
	cases := []struct{ name, provider, id string }{
		{"gateway anthropic", providers.ProviderAnthropicGateway, "claude-opus-5"},
		{"gateway openai", providers.ProviderOpenAIGateway, "gpt-5"},
		{"pro has no priority tier", providers.ProviderOpenAI, "gpt-5.4-pro"},
		{"direct opus 5.6 rejects speed", providers.ProviderAnthropic, "claude-opus-5-6"},
		{"opus 4.7 rejects speed", providers.ProviderAnthropic, "claude-opus-4-7"},
		{"opus 4.6 ignores speed", providers.ProviderAnthropic, "claude-opus-4-6"},
		{"nano has no priority tier", providers.ProviderOpenAI, "gpt-5.4-nano"},
		{"unknown model", providers.ProviderOpenAI, "no-such-model"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, ok := FastPriceFor(tc.provider, tc.id)
			assert.False(t, ok)
		})
	}
}

func TestSupportsFastMode(t *testing.T) {
	assert.True(t, SupportsFastMode("gpt-5.6-luna"))
	assert.True(t, SupportsFastMode("gpt-5.6-luna-pro"), "alias carries its own fast tier")
	assert.True(t, SupportsFastMode("claude-opus-5"))
	assert.False(t, SupportsFastMode("claude-sonnet-4-6"))
	assert.False(t, SupportsFastMode("gemini-2.5-pro"))
	assert.False(t, SupportsFastMode("unknown"))
}

func TestCatalog_FastPriceOnlyOnFirstPartyBindingsAndAboveList(t *testing.T) {
	for _, m := range Models {
		for _, b := range m.Providers {
			fast, ok := b.FastPricing()
			if !ok {
				continue
			}
			assert.Greater(t, fast.OutputUSDPer1M, b.Price.OutputUSDPer1M, "%s/%s fast output must cost more than list", m.ID, b.Provider)
			assert.InDelta(t, b.Price.CacheReadMultiplier, fast.CacheReadMultiplier, 1e-9, "%s/%s cache discount carries over", m.ID, b.Provider)
			assert.Contains(t, []string{providers.ProviderOpenAI, providers.ProviderAnthropic}, b.Provider,
				"%s: fast tier is a first-party knob, not a gateway one", m.ID)
		}
	}
}
