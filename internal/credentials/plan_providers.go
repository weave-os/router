package credentials

import (
	"context"
	"time"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/subscriptions"
)

func (b *Brokerage) PlanProviders(ctx context.Context, excluded map[string]struct{}) map[string]struct{} {
	out := map[string]struct{}{}
	if SubscriptionRoutingDisabledForRequest(ctx) || SubscriptionFundingOutOfPlayForRequest(ctx) {
		return out
	}
	now := b.Clock.Now()
	if !ClaudeSubscriptionSuppressed(ctx) && b.planCanServe(ctx, subscriptions.ProviderClaude, AnthropicSubscriptionFromContext(ctx), now) {
		out[providers.ProviderAnthropic] = struct{}{}
	}
	if !CodexSubscriptionSuppressed(ctx) && b.planCanServe(ctx, subscriptions.ProviderCodex, OpenAISubscriptionFromContext(ctx), now) {
		out[providers.ProviderOpenAI] = struct{}{}
	}
	for provider := range excluded {
		delete(out, provider)
	}
	return out
}

func (b *Brokerage) planCanServe(ctx context.Context, pool subscriptions.Provider, callerToken string, now time.Time) bool {
	if SubscriptionProviderUnavailable(ctx, pool, now) {
		return false
	}
	if callerToken != "" && !b.CallerQuotaSpent(ctx, pool, callerToken, now) {
		return true
	}
	return ManagedSubscriptionEnrolled(ctx, pool) && !ManagedSubscriptionEnrollmentUnavailable(ctx) &&
		ManagedSeatCanCover(ctx, pool, now, func(candidate ManagedSubscriptionCandidate) bool {
			return b.ManagedAccountQuotaExhausted(ctx, candidate, now)
		})
}
