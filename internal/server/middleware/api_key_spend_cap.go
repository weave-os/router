package middleware

import (
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptionlane"

	"github.com/gin-gonic/gin"
)

func WithAPIKeySpendCap(svc *billing.Service, funding credentials.CustomerFunding, coverage credentials.SubscriptionCoverage) gin.HandlerFunc {
	requireCustomerFunding(funding)
	return func(c *gin.Context) {
		log := observability.FromGin(c)
		if _, ok := requestcontext.AgentShadowEvalFromContext(c.Request.Context()); ok {
			c.Next()
			return
		}

		if subscriberAllowanceCovers(c) {
			c.Next()
			return
		}

		apiKey := APIKeyFrom(c)
		if apiKey == nil || apiKey.ID == "" {
			c.Next()
			return
		}

		subscriptionExempt := funding(c.Request.Context(), c.Request.Header, c.FullPath(), svc.ByokFeeOwed(c.Request.Context()))

		credit, err := svc.CheckAPIKeySpendCap(c.Request.Context(), apiKey.ID)
		if err != nil {
			log.Error("API key spend-cap check failed; refusing request", "err", err, "api_key_id", apiKey.ID)
			abortBillingUnavailable(c)
			return
		}
		if credit.Found && credit.CapMicros != nil && credit.SpentMicros >= *credit.CapMicros {
			kind, refused := tripSubscriptionLane(c, svc, subscriptionlane.KeySpendCapGate, subscriptionExempt)
			if !refused {
				log.Info("API key spend cap reached but subscription covers the route: serving subscription-only",
					"api_key_id", apiKey.ID,
					"spent_usd_micros", credit.SpentMicros,
					"spend_cap_usd_micros", *credit.CapMicros,
				)
				c.Next()
				return
			}
			log.Info("Request rejected: api key spend cap reached",
				"api_key_id", apiKey.ID,
				"spent_usd_micros", credit.SpentMicros,
				"spend_cap_usd_micros", *credit.CapMicros,
			)
			abortRefusal(c, kind, gin.H{
				"spent_usd_micros":     credit.SpentMicros,
				"spend_cap_usd_micros": *credit.CapMicros,
				"message":              "This router key has reached its spend cap. Mint a new key or raise the cap to continue.",
			})
			return
		}

		byok, err := svc.CheckAPIKeyByokSpendCap(c.Request.Context(), apiKey.ID)
		if err != nil {
			log.Error("API key BYOK spend-cap check failed; refusing request", "err", err, "api_key_id", apiKey.ID)
			abortBillingUnavailable(c)
			return
		}
		if byok.Found && byok.CapMicros != nil && byok.SpentMicros >= *byok.CapMicros {
			byokExempt := coverage(c.Request.Context(), c.Request.Header, c.FullPath())
			kind, refused := tripSubscriptionLane(c, svc, subscriptionlane.KeySpendCapGate, byokExempt)
			if !refused {
				log.Info("API key BYOK spend cap reached but subscription covers the route: serving subscription-only",
					"api_key_id", apiKey.ID,
					"byok_spent_usd_micros", byok.SpentMicros,
					"byok_spend_cap_usd_micros", *byok.CapMicros,
				)
				c.Next()
				return
			}
			log.Info("Request rejected: api key BYOK spend cap reached",
				"api_key_id", apiKey.ID,
				"byok_spent_usd_micros", byok.SpentMicros,
				"byok_spend_cap_usd_micros", *byok.CapMicros,
			)
			abortRefusal(c, kind, gin.H{
				"byok_spent_usd_micros":     byok.SpentMicros,
				"byok_spend_cap_usd_micros": *byok.CapMicros,
				"message":                   "This router key has reached its BYOK spend cap. Mint a new key or raise the cap to continue.",
			})
			return
		}

		c.Next()
	}
}
