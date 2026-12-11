package catalog_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/catalog"
)

func TestPromptCacheTTL(t *testing.T) {
	t.Parallel()

	// GPT-5.6-and-later OpenAI bindings carry OpenAI's documented
	// 30-minute default Responses retention (prompt_cache_options.ttl
	// unset); the field is catalog data, asserted per binding here so a
	// new model in that generation fails until it sets the field.
	for _, model := range []string{
		"gpt-5.6-luna", "gpt-5.6-luna-pro", "gpt-5.6-terra", "gpt-5.6-sol", "gpt-5.6-sol-pro",
		"gpt-6-luna", "gpt-6-sol", "gpt-6-astra", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6.2-sol", "gpt-6.2-astra",
	} {
		b, ok := catalog.BindingFor(model, providers.ProviderOpenAI)
		assert.Truef(t, ok, "%s has an OpenAI binding", model)
		assert.Equalf(t, providers.OpenAIRetainedCacheTTL, b.PromptCacheTTL,
			"%s OpenAI binding should carry the retained cache TTL", model)
		assert.Equalf(t, providers.OpenAIRetainedCacheTTL, catalog.PromptCacheTTL(providers.ProviderOpenAI, model),
			"%s should report the retained cache window", model)
	}

	// An effort suffix does not hide the binding.
	assert.Equal(t, providers.OpenAIRetainedCacheTTL, catalog.PromptCacheTTL(providers.ProviderOpenAI, "gpt-6.2-sol:high"))

	// Earlier OpenAI models keep the provider window: prompt_cache_options
	// does not apply to them (GPT-5.5 uses prompt_cache_retention instead).
	for _, model := range []string{"gpt-5", "gpt-5.5", "gpt-5.5-mini", "gpt-4.1-mini", "gpt-4.1"} {
		assert.Equalf(t, 5*time.Minute, catalog.PromptCacheTTL(providers.ProviderOpenAI, model),
			"%s should keep the short provider window", model)
	}

	// The override is binding-scoped: the same model on another provider
	// keeps that provider's window.
	assert.Equal(t, time.Hour, catalog.PromptCacheTTL(providers.ProviderAnthropic, "claude-sonnet-4-6"))
	assert.Equal(t, providers.DefaultCacheTTL, catalog.PromptCacheTTL(providers.ProviderOpenAI, "not-a-model"))
	assert.Equal(t, providers.DefaultCacheTTL, catalog.PromptCacheTTL("nonexistent-provider", "gpt-6.2-sol"))
}
