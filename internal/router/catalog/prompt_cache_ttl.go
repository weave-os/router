package catalog

import (
	"time"

	"weave-os/router/internal/providers"
)

const OpenAIResponsesDefaultPromptCacheTTL = 30 * time.Minute

func PromptCacheTTLFor(id, provider string) time.Duration {
	if b, ok := BindingFor(id, provider); ok && b.PromptCacheMinTTL > 0 {
		return b.PromptCacheMinTTL
	}
	return providers.CacheTTLFor(provider)
}
