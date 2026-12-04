package credentials_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
)

func TestGatewayModelAliasMaps_ListsOnlyUsableGatewayKeys(t *testing.T) {
	keys := []*auth.ExternalAPIKey{
		{Provider: providers.ProviderOpenAIGateway, Plaintext: []byte("k"), ModelAliases: map[string]string{"gpt-6-luna": "openai-gpt-6-luna"}},
		{Provider: providers.ProviderAnthropicGateway, ModelAliases: map[string]string{"claude-sonnet-5-5": "gateway-sonnet"}},
		{Provider: providers.ProviderOpenAI, Plaintext: []byte("k"), ModelAliases: map[string]string{"gpt-6-luna": "deployment-luna"}},
	}

	assert.Equal(t, map[string]map[string]string{
		providers.ProviderOpenAIGateway: {"gpt-6-luna": "openai-gpt-6-luna"},
	}, credentials.GatewayModelAliasMaps(keys))
}
