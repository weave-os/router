package providers

import "time"

// Anthropic is 5m because the router injects plain ephemeral breakpoints; a 1h
// window applies only when the client requests ttl:"1h" and is read from the
// recorded per-turn write TTL, not from this table.
var CacheTTL = map[string]time.Duration{
	ProviderAnthropic:        5 * time.Minute,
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
