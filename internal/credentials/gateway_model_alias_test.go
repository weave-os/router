package credentials_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
)

func TestGatewayModelAlias_ReadsOnlyTheNamedGatewaysUsableKey(t *testing.T) {
	keys := []*auth.ExternalAPIKey{
		{Provider: providers.ProviderOpenAIGateway, Plaintext: []byte("k"), ModelAliases: map[string]string{"gpt-6-luna": "openai-gpt-6-luna"}},
		{Provider: providers.ProviderAnthropicGateway, ModelAliases: map[string]string{"claude-sonnet-5-5": "gateway-sonnet"}},
		{Provider: providers.ProviderOpenAI, Plaintext: []byte("k"), ModelAliases: map[string]string{"gpt-6-luna": "deployment-luna"}},
	}

	alias, ok := credentials.GatewayModelAlias(keys, providers.ProviderOpenAIGateway, "gpt-6-luna", knownTestModels)
	assert.True(t, ok)
	assert.Equal(t, "openai-gpt-6-luna", alias)

	_, ok = credentials.GatewayModelAlias(keys, providers.ProviderAnthropicGateway, "claude-sonnet-5-5", knownTestModels)
	assert.False(t, ok, "a key without plaintext serves nothing")
	_, ok = credentials.GatewayModelAlias(keys, providers.ProviderOpenAI, "gpt-6-luna", knownTestModels)
	assert.False(t, ok, "a direct provider key is not a gateway")
	_, ok = credentials.GatewayModelAlias(keys, providers.ProviderOpenAIGateway, "gpt-5.6-sol", knownTestModels)
	assert.False(t, ok)
}

func TestGatewayModelAliasMaps_ListsUsableGatewayKeysInProviderOrder(t *testing.T) {
	keys := []*auth.ExternalAPIKey{
		{Provider: providers.ProviderOpenAIGateway, Plaintext: []byte("k"), ModelAliases: map[string]string{"gpt-6-luna": "openai-gpt-6-luna"}},
		{Provider: providers.ProviderAnthropicGateway, Plaintext: []byte("k"), ModelAliases: map[string]string{"claude-sonnet-5-5": "gateway-sonnet"}},
		{Provider: providers.ProviderOpenAI, Plaintext: []byte("k"), ModelAliases: map[string]string{"gpt-6-luna": "deployment-luna"}},
	}

	assert.Equal(t, []map[string]string{
		{"claude-sonnet-5-5": "gateway-sonnet"},
		{"gpt-6-luna": "openai-gpt-6-luna"},
	}, credentials.GatewayModelAliasMaps(keys, knownTestModels))
}

func knownTestModels(name string) (string, bool) {
	switch name {
	case "gpt-6-luna", "gpt-5.6-sol", "claude-sonnet-5-5":
		return name, true
	}
	return "", false
}

func TestGatewayModelAlias_SkipsNamesThatSpellAnotherModelOrAreShared(t *testing.T) {
	keys := []*auth.ExternalAPIKey{{Provider: providers.ProviderOpenAIGateway, Plaintext: []byte("k"), ModelAliases: map[string]string{
		"gpt-6-luna":  "gpt-5.6-sol",
		"gpt-5.6-sol": "shared-name",
		"gpt-6.2-new": "shared-name",
	}}}

	_, ok := credentials.GatewayModelAlias(keys, providers.ProviderOpenAIGateway, "gpt-6-luna", knownTestModels)
	assert.False(t, ok, "a name that spells another catalog model")
	_, ok = credentials.GatewayModelAlias(keys, providers.ProviderOpenAIGateway, "gpt-5.6-sol", knownTestModels)
	assert.False(t, ok, "a name two models share")
	assert.Empty(t, credentials.GatewayModelAliasMaps(keys, knownTestModels))
}
