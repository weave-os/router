package providers

import (
	"strconv"
	"strings"
	"time"
)

var CacheTTL = map[string]time.Duration{
	ProviderAnthropic:        time.Hour,
	ProviderOpenAI:           5 * time.Minute,
	ProviderGoogle:           5 * time.Minute,
	ProviderOpenRouter:       5 * time.Minute,
	ProviderFireworks:        5 * time.Minute,
	ProviderDeepInfra:        5 * time.Minute,
	ProviderBedrock:          5 * time.Minute,
	ProviderXAI:              5 * time.Minute,
	ProviderMeta:             5 * time.Minute,
	ProviderWafer:            5 * time.Minute,
	ProviderWaferAnthropic:   5 * time.Minute,
	ProviderAnthropicGateway: 5 * time.Minute,
	ProviderOpenAIGateway:    5 * time.Minute,
}

const DefaultCacheTTL = 5 * time.Minute

func CacheTTLFor(provider string) time.Duration {
	if ttl, ok := CacheTTL[provider]; ok {
		return ttl
	}
	return DefaultCacheTTL
}

// OpenAIRetainedCacheTTL is OpenAI's documented default prompt-cache
// retention for Responses models that support prompt_cache_options.ttl
// when the request does not state a TTL. Earlier OpenAI models keep the
// short provider window above.
const OpenAIRetainedCacheTTL = 30 * time.Minute

// CacheTTLForModel is CacheTTLFor refined by model generation: a pin
// served by a retained-cache OpenAI model stays warm for
// OpenAIRetainedCacheTTL, not the provider-wide five minutes.
func CacheTTLForModel(provider, model string) time.Duration {
	if provider == ProviderOpenAI && supportsRetainedPromptCache(model) {
		return OpenAIRetainedCacheTTL
	}
	return CacheTTLFor(provider)
}

// supportsRetainedPromptCache reports whether model IDs in the GPT-5
// generation and later carry prompt_cache_options.ttl support. The
// effort suffix, when present, is not part of the generation.
func supportsRetainedPromptCache(model string) bool {
	base, _, _ := strings.Cut(strings.TrimSpace(model), ":")
	rest, ok := strings.CutPrefix(base, "gpt-")
	if !ok {
		return false
	}
	end := strings.IndexFunc(rest, func(r rune) bool {
		return r == '.' || r == '-'
	})
	if end < 0 {
		end = len(rest)
	}
	major, err := strconv.Atoi(rest[:end])
	return err == nil && major >= 5
}
