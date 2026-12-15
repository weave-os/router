package catalog

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
)

const deadFireworksDeepSeekV4Pro = "accounts/fireworks/models/deepseek-v4-pro"

func TestDeepSeekV4ProBindingsDoNotUseDeadFireworksModel(t *testing.T) {
	for _, modelID := range []string{"deepseek/deepseek-v4-pro", "deepseek/deepseek-v4-pro-0813"} {
		model, ok := ByID(modelID)
		require.True(t, ok)
		require.Len(t, model.Providers, 2)
		assert.Equal(t, providers.ProviderOpenRouter, model.Providers[0].Provider)
		assert.Equal(t, providers.ProviderConcentrate, model.Providers[1].Provider)
		assert.Equal(t, strings.TrimPrefix(modelID, "deepseek/"), model.Providers[1].UpstreamID)
		for _, binding := range model.Providers {
			assert.NotEqual(t, deadFireworksDeepSeekV4Pro, binding.UpstreamID)
			_, hasDeploymentKey := providers.APIKeyEnvVars[binding.Provider]
			assert.Truef(t, hasDeploymentKey, "%s should be a deployment-keyed provider", binding.Provider)
		}
	}
	for _, model := range Models {
		for _, binding := range model.Providers {
			assert.NotEqual(t, deadFireworksDeepSeekV4Pro, binding.UpstreamID, "%s/%s uses the retired Fireworks slug", model.ID, binding.Provider)
		}
	}
}
