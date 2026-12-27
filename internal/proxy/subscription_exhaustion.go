package proxy

import (
	"context"
	"net/http"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

func (s *Service) claudeSubscriptionExhausted(ctx context.Context, headers http.Header) bool {
	return ownClaudeLoginRejected(ctx, headers, s.credentials.UsageObserver) && !credentials.PickedModelOnOwnPlan(ctx) || s.anthropicSubscriptionObservedExhausted(ctx, headers)
}

func suppressExhaustedClaudePlan(ctx context.Context, s *Service, headers http.Header, decision router.Decision) context.Context {
	if !s.claudeSubscriptionExhausted(ctx, headers) {
		return ctx
	}
	ctx = credentials.WithSuppressedClaudeSubscription(ctx)
	return withExhaustedPlanReconnectNudge(ctx, claudeSubscriptionReconnectNudge(ctx, headers, s.credentials.UsageObserver), &s.credentials, decision.Provider, decision.Model)
}

func suppressExhaustedCodexPlan(ctx context.Context, s *Service, headers http.Header, decision router.Decision) context.Context {
	if !s.codexSubscriptionExhausted(ctx, headers) {
		return ctx
	}
	ctx = credentials.WithSuppressedCodexSubscription(ctx)
	return withExhaustedPlanReconnectNudge(ctx, codexSubscriptionReconnectNudge(ctx, headers, s.credentials.UsageObserver), &s.credentials, decision.Provider, decision.Model)
}

func suppressExhaustedChatPlans(ctx context.Context, s *Service, headers http.Header, decision router.Decision) context.Context {
	ctx = suppressExhaustedCodexPlan(ctx, s, headers, decision)
	if decision.Provider == providers.ProviderAnthropic {
		return suppressExhaustedClaudePlan(ctx, s, headers, decision)
	}
	if s.claudeSubscriptionExhausted(ctx, headers) {
		return credentials.WithSuppressedClaudeSubscription(ctx)
	}
	return ctx
}

func (s *Service) anthropicSubscriptionObservedExhausted(ctx context.Context, headers http.Header) bool {
	if s.credentials.UsageObserver == nil {
		return false
	}
	_, anthroTok := credentials.PresentSubscriptionTokens(ctx, headers)
	return credentials.ClaudeSubscriptionObservedExhausted(s.credentials.UsageObserver, anthroTok, claudeSubscriptionFacts(ctx))
}

func claudeSnapshotUnservable(ctx context.Context, snap usage.Snapshot) bool {
	return credentials.ClaudeSnapshotUnservable(claudeSubscriptionFacts(ctx), snap)
}

func claudeSubscriptionFacts(ctx context.Context) credentials.ClaudeSubscriptionFacts {
	reason, subscriptionOnly := billing.SubscriptionOnlyReasonFromContext(ctx)
	return credentials.ClaudeSubscriptionFacts{
		EnterpriseOnly:       credentials.ClaudeEnterpriseOnly(ctx),
		PickedModelOnOwnPlan: credentials.PickedModelOnOwnPlan(ctx),
		OwnOverageBeforePool: credentials.OwnOverageBeforePool(ctx),
		EnterpriseSubscriptionOnly: subscriptionOnly && reason != billing.SubscriptionOnlyLinkedFirst &&
			credentials.ClaudeSubscriptionPlan(ctx) == providers.SubscriptionPlanEnterprise,
		NoPaidFallback: billing.WeaveCreditsDeniedFromContext(ctx) && credentials.UsableBYOK(ctx, providers.ProviderAnthropic) == nil &&
			!credentials.LinkedClaudeSeatConnected(ctx),
	}
}
