package proxy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/catalog"
)

func TestServedProviderPricingUsesServingBinding(t *testing.T) {
	const model = "deepseek/deepseek-v4-pro"

	fireworks, ok := catalog.PriceFor(providers.ProviderFireworks, model)
	require.True(t, ok)
	openRouter, ok := catalog.PriceFor(providers.ProviderOpenRouter, model)
	require.True(t, ok)
	require.NotEqual(t, fireworks, openRouter, "fixture model must price differently per provider")

	assert.Equal(t, fireworks, servedProviderPricing(providers.ProviderFireworks, model))
	assert.Equal(t, openRouter, servedProviderPricing(providers.ProviderOpenRouter, model))

	primary, ok := catalog.PrimaryPriceFor(model)
	require.True(t, ok)
	assert.Equal(t, primary, servedProviderPricing("no-such-provider", model), "unknown provider falls back to the primary price")
}
