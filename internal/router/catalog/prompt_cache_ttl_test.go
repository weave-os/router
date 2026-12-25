package catalog_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/catalog"
)

func TestPromptCacheTTLForOpenAIResponsesDefaultRetention(t *testing.T) {
	for _, id := range []string{
		"gpt-5.6-luna", "gpt-5.6-luna-pro", "gpt-5.6-terra", "gpt-5.6-sol", "gpt-5.6-sol-pro",
		"gpt-6-astra", "gpt-6-sol", "gpt-6-luna", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6.2-sol", "gpt-6.2-astra", "gpt-6.3-astra",
	} {
		assert.Equal(t, 30*time.Minute, catalog.PromptCacheTTLFor(id, providers.ProviderOpenAI),
			"%s on OpenAI keeps its prefix for the Responses API's documented 30-minute minimum", id)
	}
}

func TestPromptCacheTTLForFallsBackToTheProviderDefault(t *testing.T) {
	for _, tc := range []struct {
		name, id, provider string
		want               time.Duration
	}{
		{name: "OpenAI model before GPT-5.6", id: "gpt-5.5", provider: providers.ProviderOpenAI, want: 5 * time.Minute},
		{name: "GPT-5.6 through OpenRouter", id: "gpt-5.6-sol", provider: providers.ProviderOpenRouter, want: 5 * time.Minute},
		{name: "Anthropic", id: "claude-sonnet-4-5", provider: providers.ProviderAnthropic, want: time.Hour},
		{name: "unknown model", id: "not-a-model", provider: providers.ProviderOpenAI, want: providers.CacheTTLFor(providers.ProviderOpenAI)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, catalog.PromptCacheTTLFor(tc.id, tc.provider))
		})
	}
}
