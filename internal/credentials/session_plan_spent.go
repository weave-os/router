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
	codex, claude := PresentSubscriptionTokens(ctx, headers)
	callerLogin := pool == subscriptions.ProviderCodex && codex != "" || pool == subscriptions.ProviderClaude && claude != ""
	linkedSpent := LinkedPlanSpent(ctx, pool, now, servesPastQuota)
	if callerLogin {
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

func SessionPlanRecovered(ctx context.Context, pool subscriptions.Provider, now time.Time) bool {
	return linkedSeatsConnected(ctx, pool) && !LinkedPlanSpent(ctx, pool, now, func(ManagedSubscriptionCandidate) bool { return false })
}
