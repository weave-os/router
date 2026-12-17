package providers_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
)

func TestCacheTTLFor(t *testing.T) {
	t.Parallel()

	// Router-injected Anthropic breakpoints are 5m; 1h is opt-in per request.
	assert.Equal(t, 5*time.Minute, providers.CacheTTLFor(providers.ProviderAnthropic),
		"anthropic should default to the 5m window the router injects")

	// The OSS/compat providers cache best-effort on a minutes-scale window.
	assert.Equal(t, 5*time.Minute, providers.CacheTTLFor(providers.ProviderFireworks),
		"fireworks should report the short best-effort window")

	// Unknown providers fall back to the conservative default.
	assert.Equal(t, providers.DefaultCacheTTL, providers.CacheTTLFor("nonexistent-provider"),
		"unknown provider should fall back to the default TTL")
}
