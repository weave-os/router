package proxy

import (
	"context"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	credentialusage "weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/taskarm"
	"weave-os/router/internal/router/turntype"
)

func serviceSelection(ctx context.Context, s *Service, f settlementBillingFacts) *billing.ServiceSelection {
	if !s.billing.CapturesRouterService() {
		return nil
	}
	_, _, source := s.credentialKeyParts(ctx)
	return &billing.ServiceSelection{
		SharedKey:    auth.UnidentifiedKeyUser(ctx, requestcontext.APIKeyIDFromContext(ctx)),
		RequestStart: f.requestStart, Provider: f.finalProvider, Reason: f.decision.Reason,
		Automatic: automaticSelection(ctx, f), Delivered: f.proxyErr == nil && ctx.Err() == nil,
		CredentialSource: source, FundingSource: winningFunding(ctx, source),
		Usage: f.extractor.UsageFacts(),
	}
}

func automaticSelection(ctx context.Context, f settlementBillingFacts) bool {
	route := f.routeRes
	if route.TurnType != turntype.MainLoop && route.TurnType != turntype.ToolResult && route.TurnType != turntype.SubAgentDispatch {
		return false
	}
	if route.HardPinned || route.UserForced || f.decision.UserForcedModel() || policyPinHonoured(ctx) || route.UsageBypass || route.CallerModelPassthrough || callerModelPassthroughActive(ctx) {
		return false
	}
	if f.decision.Metadata != nil && f.decision.Metadata.PolicyPinHonoured {
		return false
	}
	return !f.taskArm.assigned || f.taskArm.assignment.Arm != taskarm.ArmControl
}

func winningFunding(ctx context.Context, source string) string {
	creds := credentials.CredentialsFromContext(ctx)
	subscription := credentials.ServedOnSubscription(ctx)
	switch source {
	case requestcontext.SourceBYOK, requestcontext.SourceClient:
		if !subscription && credentials.CustomerFunded(creds) && creds.Source == source {
			return "customer_key"
		}
	case requestcontext.SourceSubscription, requestcontext.SourceSubscriptionOverage, requestcontext.SourceCodexSubscription, requestcontext.SourceGoogleSubscription:
		if subscription && !credentials.ServedOnBYOK(ctx) {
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
	if creds != nil && creds.OAuth && servedClaudeSubscriptionPlan(ctx, creds) == providers.SubscriptionPlanEnterprise {
		return "enterprise"
	}
	if source == requestcontext.SourceSubscriptionOverage {
		headers := credentials.UnifiedLimitHeadersFrom(ctx)
		claim := credentialusage.AnthropicClaim(headers["anthropic-ratelimit-unified-representative-claim"])
		if !credentialusage.PaidAnthropicOverage(claim, headers["anthropic-ratelimit-unified-overage-in-use"]) {
			return "unknown"
		}
		return "subscription_overage"
	}
	return "subscription"
}
