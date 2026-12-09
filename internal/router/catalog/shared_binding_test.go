package catalog

import (
	"testing"

	"weave-os/router/internal/providers"

	"github.com/stretchr/testify/assert"
)

func TestIsSharedBinding(t *testing.T) {
	assert.True(t, IsSharedBinding(providers.ProviderFireworks))
	assert.True(t, IsSharedBinding(providers.ProviderOpenRouter))
	assert.False(t, IsSharedBinding(providers.ProviderAnthropicGateway))
	assert.False(t, IsSharedBinding(providers.ProviderOpenAIGateway))
	assert.False(t, IsSharedBinding(""))
}
