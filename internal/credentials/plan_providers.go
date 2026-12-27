package credentials

import (
	"context"
	"net/http"
	"time"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptions"
)

type callerSubscriptionLoginsContextKey struct{}

func WithCallerSubscriptionLogins(ctx context.Context, headers http.Header) context.Context {
	if headers == nil {
		return ctx
	}
	logins := http.Header{}
	for _, name := range []string{"Authorization", "X-Api-Key", requestcontext.ChatGPTAccountIDHeader} {
		if v := headers.Get(name); v != "" {
			logins.Set(name, v)
		}
	}
	return context.WithValue(ctx, callerSubscriptionLoginsContextKey{}, logins)
}

func (b *Brokerage) PlanProviders(ctx context.Context, headers http.Header, excluded map[string]struct{}) map[string]struct{} {
	out := map[string]struct{}{}
	if headers == nil {
		headers, _ = ctx.Value(callerSubscriptionLoginsContextKey{}).(http.Header)
	}
	if SubscriptionRoutingDisabledForRequest(ctx) || SubscriptionFundingOutOfPlayForRequest(ctx) {
		return out
	}
	now := b.Clock.Now()
	codexToken, claudeToken := PresentSubscriptionTokens(ctx, headers)
	if !ClaudeSubscriptionSuppressed(ctx) && b.planCanServe(ctx, subscriptions.ProviderClaude, claudeToken, now) {
		out[providers.ProviderAnthropic] = struct{}{}
	}
	if !CodexSubscriptionSuppressed(ctx) && !CodexChatEndpoint(ctx) && b.planCanServe(ctx, subscriptions.ProviderCodex, codexToken, now) {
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
	clientApp := requestcontext.ClientIdentityFrom(ctx).ClientApp
	return b.ManagedSubscriptions != nil && ManagedSubscriptionEnrolled(ctx, pool) && !ManagedSubscriptionEnrollmentUnavailable(ctx) &&
		ManagedSeatCanCover(ctx, pool, now, func(candidate ManagedSubscriptionCandidate) bool {
			return b.ManagedAccountQuotaExhausted(ctx, candidate, now) ||
				(pool == subscriptions.ProviderClaude && b.SubscriptionModels.ManagedClientAppDenied(candidate.AccountID, providers.ProviderAnthropic, clientApp, now))
		})
}

func WithoutSuppressedModelPlans(ctx context.Context, model string, plans map[string]struct{}) map[string]struct{} {
	if claudeModelSuppressed(ctx, model) {
		delete(plans, providers.ProviderAnthropic)
	}
	if codexModelSuppressed(ctx, model) {
		delete(plans, providers.ProviderOpenAI)
	}
	return plans
}
