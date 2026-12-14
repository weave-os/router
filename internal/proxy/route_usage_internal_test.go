package proxy

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

func TestRouteUsageInputTokens(t *testing.T) {
	huge := router.RouteUsageReport{InputTokens: math.MaxInt32, CacheReadInputTokens: math.MaxInt32, CacheCreationInputTokens: 2}

	assert.Equal(t, 10, routeUsageInputTokens(providers.ProviderAnthropic, router.RouteUsageReport{InputTokens: 10, CacheReadInputTokens: 90}), "Anthropic input_tokens already excludes cache")
	assert.Equal(t, 100, routeUsageInputTokens(providers.ProviderOpenAI, router.RouteUsageReport{InputTokens: 10, CacheReadInputTokens: 80, CacheCreationInputTokens: 10}), "other providers count cache inside input")
	assert.Equal(t, math.MaxInt32, routeUsageInputTokens(providers.ProviderOpenAI, huge), "the sum must fit the int32 column")
}
