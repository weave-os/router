package catalog

import "time"

type ProviderBinding struct {
	Provider                            string
	UpstreamID                          string
	Price                               Pricing
	FastPrice                           Pricing
	MaxImagesPerRequest                 int
	ContextWindow                       int
	MaxOutputTokens                     int
	SubscriptionOverflowOnly            bool
	ForceModelOnly                      bool
	AcceptsCrossModelThinkingSignatures bool
	PromptCacheMinTTL                   time.Duration
}
