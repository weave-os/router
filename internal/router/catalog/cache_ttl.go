package catalog

import (
	"strings"
	"time"

	"weave-os/router/internal/providers"
)

// PromptCacheTTL is the prompt-cache lifetime for model served by
// provider: the binding's PromptCacheTTL override when the catalog sets
// one, otherwise the provider-wide window from providers.CacheTTLFor.
// Model may carry an effort suffix ("model:high"); the base model is used.
func PromptCacheTTL(provider, model string) time.Duration {
	for _, id := range []string{model, baseModelID(model)} {
		if b, ok := BindingFor(id, provider); ok && b.PromptCacheTTL > 0 {
			return b.PromptCacheTTL
		}
	}
	return providers.CacheTTLFor(provider)
}

func baseModelID(model string) string {
	base, _, _ := strings.Cut(strings.TrimSpace(model), ":")
	return base
}
