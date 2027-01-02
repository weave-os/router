package credentials

import (
	"context"
	"crypto/subtle"

	credentialusage "weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

func WinningFunding(ctx context.Context, source string) string {
	creds := CredentialsFromContext(ctx)
	subscription := ServedOnSubscription(ctx)
	switch source {
	case requestcontext.SourceBYOK, requestcontext.SourceClient:
		if !subscription && CustomerFunded(creds) && creds.Source == source {
			return "customer_key"
		}
	case requestcontext.SourceSubscription, requestcontext.SourceSubscriptionOverage, requestcontext.SourceCodexSubscription, requestcontext.SourceGoogleSubscription:
		if subscription && !ServedOnBYOK(ctx) {
			return subscriptionFunding(ctx, creds, source)
		}
	case "":
		if !subscription && creds == nil {
			return "weave"
		}
	}
	return "unknown"
}

func subscriptionFunding(ctx context.Context, creds *requestcontext.Credentials, source string) string {
	if source != requestcontext.SourceSubscription && source != requestcontext.SourceSubscriptionOverage {
		return "subscription"
	}
	if creds != nil && creds.OAuth && ServedClaudeSubscriptionPlan(ctx, creds) == providers.SubscriptionPlanEnterprise {
		return "enterprise"
	}
	if source == requestcontext.SourceSubscriptionOverage {
		headers := UnifiedLimitHeadersFrom(ctx)
		claim := credentialusage.AnthropicClaim(headers["anthropic-ratelimit-unified-representative-claim"])
		if !credentialusage.PaidAnthropicOverage(claim, headers["anthropic-ratelimit-unified-overage-in-use"]) {
			return "unknown"
		}
		return "subscription_overage"
	}
	return "subscription"
}

func ServedClaudeSubscriptionPlan(ctx context.Context, creds *requestcontext.Credentials) providers.SubscriptionPlan {
	if creds.SubscriptionPlan != "" {
		return creds.SubscriptionPlan
	}
	usage, _ := ctx.Value(ManagedSubscriptionUsageContextKey{}).(*ManagedSubscriptionUsage)
	if usage == nil || usage.Finished || usage.AttemptedClaudeCredentials == nil || subtle.ConstantTimeCompare(usage.AttemptedClaudeCredentials.APIKey, creds.APIKey) != 1 {
		return ""
	}
	return usage.AttemptedClaudeCredentials.SubscriptionPlan
}
