package credentials_test

import (
	"testing"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWithSharedSurfaceKeysAddsMessagesSurface(t *testing.T) {
	stored := &auth.ExternalAPIKey{ID: "ext-1", Provider: providers.ProviderConcentrate, Plaintext: []byte("sk-byok"), FundingPriority: auth.FundingPriorityKeyFirst, ModelAliases: map[string]string{"kimi-k3": "moonshot/kimi-k3", "claude-sonnet-4-6": "anthropic/claude-sonnet-4-6"}}
	keys := []*auth.ExternalAPIKey{stored}

	got := credentials.WithSharedSurfaceKeys(keys)

	require.Len(t, got, 2)
	assert.Same(t, stored, got[0])
	assert.Equal(t, providers.ProviderConcentrateAnthropic, got[1].Provider)
	assert.Equal(t, stored.ID, got[1].ID)
	assert.Equal(t, stored.Plaintext, got[1].Plaintext)
	assert.Equal(t, stored.FundingPriority, got[1].FundingPriority)
	assert.Equal(t, map[string]string{"claude-sonnet-4-6": "anthropic/claude-sonnet-4-6"}, got[1].ModelAliases)
	assert.Equal(t, providers.ProviderConcentrate, stored.Provider)
	assert.Len(t, stored.ModelAliases, 2)
	assert.Len(t, keys, 1)
}

func TestWithSharedSurfaceKeysKeepsExplicitSurfaceKey(t *testing.T) {
	keys := []*auth.ExternalAPIKey{
		{ID: "ext-1", Provider: providers.ProviderConcentrate, Plaintext: []byte("sk-chat")},
		{ID: "ext-2", Provider: providers.ProviderConcentrateAnthropic, Plaintext: []byte("sk-messages")},
	}

	assert.Equal(t, keys, credentials.WithSharedSurfaceKeys(keys))
}

func TestWithSharedSurfaceKeysSkipsCustomBaseURL(t *testing.T) {
	keys := []*auth.ExternalAPIKey{
		{ID: "ext-1", Provider: providers.ProviderConcentrate, BaseURL: "https://proxy.example.com/v1", Plaintext: []byte("sk-byok")},
	}

	assert.Equal(t, keys, credentials.WithSharedSurfaceKeys(keys))
}

func TestWithSharedSurfaceKeysIgnoresOtherProviders(t *testing.T) {
	keys := []*auth.ExternalAPIKey{{ID: "ext-1", Provider: providers.ProviderTogether, Plaintext: []byte("sk-byok")}}

	assert.Equal(t, keys, credentials.WithSharedSurfaceKeys(keys))
	assert.Nil(t, credentials.WithSharedSurfaceKeys(nil))
}

func TestWithSharedSurfaceKeysAddsScenepondMessagesSurface(t *testing.T) {
	stored := &auth.ExternalAPIKey{ID: "ext-sp", Provider: providers.ProviderScenepond, Plaintext: []byte("sk-sp-byok"), FundingPriority: auth.FundingPriorityKeyFirst}
	got := credentials.WithSharedSurfaceKeys([]*auth.ExternalAPIKey{stored})

	require.Len(t, got, 2)
	assert.Same(t, stored, got[0])
	assert.Equal(t, providers.ProviderScenepondAnthropic, got[1].Provider)
	assert.Equal(t, stored.Plaintext, got[1].Plaintext)
}
