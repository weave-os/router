package catalog

import (
	"slices"
	"time"
)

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
	PromptCacheMinTTL                   time.Duration
}

func withOverlayBindingsBeforeOverflow(models []Model, overlays map[string][]ProviderBinding) []Model {
	for i := range models {
		extra := overlays[models[i].ID]
		if len(extra) == 0 {
			continue
		}
		at := len(models[i].Providers)
		for at > 0 && models[i].Providers[at-1].SubscriptionOverflowOnly {
			at--
		}
		models[i].Providers = slices.Insert(slices.Clone(models[i].Providers), at, extra...)
	}
	return models
}
