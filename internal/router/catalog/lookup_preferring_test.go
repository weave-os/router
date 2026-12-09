package catalog_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/catalog"
)

func TestResolveBindingPreferring(t *testing.T) {
	available := map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderAnthropicGateway: {}}

	b, ok := catalog.ResolveBindingPreferring("claude-sonnet-5-5", providers.ProviderAnthropicGateway, available)
	require.True(t, ok)
	assert.Equal(t, providers.ProviderAnthropicGateway, b.Provider, "the preferred provider wins when it serves the model")

	b, ok = catalog.ResolveBindingPreferring("claude-sonnet-5-5", providers.ProviderDeepInfra, available)
	require.True(t, ok)
	assert.Equal(t, providers.ProviderAnthropic, b.Provider, "otherwise the first available binding is used")

	b, ok = catalog.ResolveBindingPreferring("claude-opus-5-5", providers.ProviderOpenAIGateway, map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenAIGateway: {}})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderAnthropic, b.Provider, "a preferred provider from another wire family does not take the binding")

	_, ok = catalog.ResolveBindingPreferring("claude-sonnet-5-5", providers.ProviderDeepInfra, map[string]struct{}{})
	assert.False(t, ok)
}
