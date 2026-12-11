package catalog

import "time"

type ProviderBinding struct {
	Provider                            string
	UpstreamID                          string
	Price                               Pricing
	FastPrice                           Pricing
	MaxImagesPerRequest                 int
	ContextWindow                       int
	SubscriptionOverflowOnly            bool
	ForceModelOnly                      bool
	AcceptsCrossModelThinkingSignatures bool
	// PromptCacheTTL overrides providers.CacheTTLFor for this binding when
	// the upstream documents a longer default prompt-cache retention for
	// the model than the provider-wide window (for example OpenAI's
	// 30-minute Responses default on GPT-5.6-and-later models).
	PromptCacheTTL time.Duration
}
