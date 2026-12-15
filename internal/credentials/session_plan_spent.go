package credentials

import (
	"context"
	"net/http"
	"slices"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/subscriptions"
)

func SessionPlanSpent(ctx context.Context, headers http.Header, pool subscriptions.Provider, now time.Time, callerLoginSpent bool, servesPastQuota func(ManagedSubscriptionCandidate) bool) bool {
	linkedSpent := LinkedPlanSpent(ctx, pool, now, servesPastQuota)
	if callerLoginFor(ctx, headers, pool) {
		return callerLoginSpent && !linkedSeatFailedThisTurn(ctx, pool) && (linkedSpent || !linkedSeatsConnected(ctx, pool))
	}
	return linkedSpent
}

func linkedSeatFailedThisTurn(ctx context.Context, pool subscriptions.Provider) bool {
	turn, _ := ctx.Value(ManagedSubscriptionUsageContextKey{}).(*ManagedSubscriptionUsage)
	candidates, _ := ctx.Value(ManagedSubscriptionCandidatesContextKey{}).([]ManagedSubscriptionCandidate)
	return turn != nil && slices.ContainsFunc(candidates, func(candidate ManagedSubscriptionCandidate) bool {
		_, failed := turn.QuotaExhaustedAccounts[candidate.AccountID]
		return failed && candidate.Provider == auth.SubscriptionProvider(pool)
	})
}

func SessionPlanRecovered(ctx context.Context, headers http.Header, pool subscriptions.Provider, now time.Time) bool {
	if !linkedSeatsConnected(ctx, pool) {
		return callerLoginFor(ctx, headers, pool)
	}
	return !LinkedPlanSpent(ctx, pool, now, func(ManagedSubscriptionCandidate) bool { return false })
}

func callerLoginFor(ctx context.Context, headers http.Header, pool subscriptions.Provider) bool {
	codex, claude := PresentSubscriptionTokens(ctx, headers)
	return pool == subscriptions.ProviderCodex && codex != "" || pool == subscriptions.ProviderClaude && claude != ""
}
