package middleware

import (
	"context"
	"net/http"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/refusal"

	"github.com/gin-gonic/gin"
)

const fundingDryRunRefusedMessage = "Weave credits are turned off for your organization, and none of your plans or provider API keys can serve requests. Add a provider key and turn on \"Use my provider keys\", or allow Weave credits in settings."

const byokFeeSettledByBalanceGate = false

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
			message := fundingDryRunRefusedMessage
			if plan, missingSubscriber := credentials.MissingCallerSubscriberPlan(ctx); missingSubscriber {
				message = (&credentials.MissingSubscriberAllowanceError{Plan: plan}).UserMessage()
			}
			abortRefusal(c, refusal.WeaveCreditsDisabled, gin.H{
				"message":       message,
				"providers_url": refusal.ProvidersURL,
			})
			return
		}
		c.Next()
	}
}
