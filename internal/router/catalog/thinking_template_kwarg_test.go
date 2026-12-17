package catalog

import (
	"testing"

	"weave-os/router/internal/providers"

	"github.com/stretchr/testify/assert"
)

func TestAcceptsThinkingTemplateKwarg(t *testing.T) {
	assert.True(t, AcceptsThinkingTemplateKwarg(deepSeekV4_1Flash, providers.ProviderMakora))
	assert.False(t, AcceptsThinkingTemplateKwarg(deepSeekV4_1Flash, providers.ProviderFireworks))
	assert.False(t, AcceptsThinkingTemplateKwarg(deepSeekV4_1Flash, providers.ProviderOpenRouter))
	assert.False(t, AcceptsThinkingTemplateKwarg(deepSeekV4_1Flash, ""))
	assert.False(t, AcceptsThinkingTemplateKwarg("xiaomi/mimo-v2.6-flash", providers.ProviderMakora))
}
