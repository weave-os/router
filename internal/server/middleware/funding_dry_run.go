package middleware

import (
	"context"
	"net/http"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/refusal"
	"weave-os/router/internal/subscriptions/entitlement"

	"github.com/gin-gonic/gin"
)

const fundingDryRunRefusedMessage = "Weave credits are turned off for your organization, and none of your plans or provider API keys can serve requests. Add a provider key and turn on \"Use my provider keys\", or allow Weave credits in settings."

const byokFeeSettledByBalanceGate = false

func fundingDryRunRefusedMessageFor(ctx context.Context) string {
	if plan, ok := entitlement.UnresolvedCallerPlanFromContext(ctx); ok {
		return refusal.UnresolvedCallerWeaveCreditsMessage(string(plan))
	}
	return fundingDryRunRefusedMessage
}

func FundingForRoute(routePath string, funding credentials.CustomerFunding) credentials.CustomerFunding {
	return func(ctx context.Context, headers http.Header, _ string, byokFeeOwed bool) bool {
		return funding(ctx, headers, routePath, byokFeeOwed)
	}
}

func CoverageForRoute(routePath string, coverage credentials.SubscriptionCoverage) credentials.SubscriptionCoverage {
	return func(ctx context.Context, headers http.Header, _ string) bool {
		return coverage(ctx, headers, routePath)
	}
}

func RequireFundingWhenCreditsDenied(funding credentials.CustomerFunding) gin.HandlerFunc {
	requireCustomerFunding(funding)
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		if billing.WeaveCreditsDeniedFromContext(ctx) && !funding(ctx, c.Request.Header, c.FullPath(), byokFeeSettledByBalanceGate) {
			abortRefusal(c, refusal.WeaveCreditsDisabled, gin.H{
				"message":       fundingDryRunRefusedMessageFor(ctx),
				"providers_url": refusal.ProvidersURL,
			})
			return
		}
		c.Next()
	}
}
