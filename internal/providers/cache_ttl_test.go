package providers_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
)

func TestCacheTTLFor(t *testing.T) {
	t.Parallel()

	// Anthropic sells a 1h extended cache; the pin TTL is sized to it.
	assert.Equal(t, time.Hour, providers.CacheTTLFor(providers.ProviderAnthropic),
		"anthropic should report the 1h extended-cache window")

	// The OSS/compat providers cache best-effort on a minutes-scale window.
	assert.Equal(t, 5*time.Minute, providers.CacheTTLFor(providers.ProviderFireworks),
		"fireworks should report the short best-effort window")

	// Unknown providers fall back to the conservative default.
	assert.Equal(t, providers.DefaultCacheTTL, providers.CacheTTLFor("nonexistent-provider"),
		"unknown provider should fall back to the default TTL")
}

func TestCacheTTLForModel(t *testing.T) {
	t.Parallel()

	// GPT-5-and-later OpenAI models carry OpenAI's documented 30-minute
	// default Responses cache retention.
	for _, model := range []string{"gpt-5", "gpt-5.5", "gpt-5.6-luna", "gpt-6.2-sol", "gpt-6.2-sol:high"} {
		assert.Equal(t, providers.OpenAIRetainedCacheTTL, providers.CacheTTLForModel(providers.ProviderOpenAI, model),
			"%s should report the retained Responses cache window", model)
	}

	// Earlier OpenAI models and other providers keep the provider window.
	assert.Equal(t, 5*time.Minute, providers.CacheTTLForModel(providers.ProviderOpenAI, "gpt-4.1-mini"),
		"gpt-4.1-mini should keep the short provider window")
	assert.Equal(t, time.Hour, providers.CacheTTLForModel(providers.ProviderAnthropic, "gpt-6.2-sol"),
		"the retained window is OpenAI-only")
	assert.Equal(t, providers.DefaultCacheTTL, providers.CacheTTLForModel("nonexistent-provider", "gpt-6.2-sol"),
		"unknown providers fall back to the default TTL")
}
