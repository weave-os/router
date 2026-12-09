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

	b, ok := catalog.ResolveBindingPreferring("claude-sonnet-5-5", providers.ProviderAnthropicGateway, available, nil)
	require.True(t, ok)
	assert.Equal(t, providers.ProviderAnthropicGateway, b.Provider, "the preferred provider wins when it serves the model")

	b, ok = catalog.ResolveBindingPreferring("claude-sonnet-5-5", providers.ProviderDeepInfra, available, nil)
	require.True(t, ok)
	assert.Equal(t, providers.ProviderAnthropic, b.Provider, "otherwise the first available binding is used")

	b, ok = catalog.ResolveBindingPreferring("claude-opus-5-5", providers.ProviderOpenAIGateway, map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenAIGateway: {}}, nil)
	require.True(t, ok)
	assert.Equal(t, providers.ProviderAnthropic, b.Provider, "a preferred provider from another wire family does not take the binding")

	_, ok = catalog.ResolveBindingPreferring("claude-sonnet-5-5", providers.ProviderDeepInfra, map[string]struct{}{}, nil)
	assert.False(t, ok)

	gateway := map[string]struct{}{providers.ProviderAnthropicGateway: {}, providers.ProviderOpenAIGateway: {}}
	b, ok = catalog.ResolveBindingPreferring("z-ai/glm-5.3-flash", providers.ProviderAnthropicGateway, gateway, map[string][]string{"z-ai/glm-5.3-flash": {providers.ProviderOpenAIGateway}})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderOpenAIGateway, b.Provider, "a gateway alias binds a model with no static gateway binding")
}
