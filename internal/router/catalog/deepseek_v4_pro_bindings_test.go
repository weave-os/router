package catalog

import (
	"strings"
	"testing"

	"weave-os/router/internal/providers"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const deadFireworksDeepSeekV4Pro = "accounts/fireworks/models/deepseek-v4-pro"

func TestDeepSeekV4ProHasNoFireworksBinding(t *testing.T) {
	var seen []string
	for _, m := range Models {
		if !strings.HasPrefix(m.ID, "deepseek/deepseek-v4-pro") {
			continue
		}
		seen = append(seen, m.ID)
		for _, b := range m.Providers {
			assert.NotEqual(t, providers.ProviderFireworks, b.Provider, "%s must not bind Fireworks", m.ID)
		}
		_, ok := BindingFor(m.ID, providers.ProviderOpenRouter)
		assert.True(t, ok, "%s keeps its OpenRouter binding", m.ID)
	}
	require.Subset(t, seen, []string{"deepseek/deepseek-v4-pro", "deepseek/deepseek-v4-pro-0813"})
}

func TestNoModelBindsDeadFireworksDeepSeekV4ProSlug(t *testing.T) {
	for _, m := range Models {
		for _, b := range m.Providers {
			assert.NotEqual(t, deadFireworksDeepSeekV4Pro, b.UpstreamID, "%s/%s uses a slug Fireworks answers 404 model_not_found for", m.ID, b.Provider)
		}
	}
}
