package providers

import "time"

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
	ProviderAIMLAPI:          5 * time.Minute,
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
