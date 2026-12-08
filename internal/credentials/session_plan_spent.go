package credentials

import (
	"context"
	"net/http"
	"time"

	"weave-os/router/internal/subscriptions"
)

func SessionPlanSpent(ctx context.Context, headers http.Header, pool subscriptions.Provider, now time.Time, callerLoginSpent bool, servesPastQuota func(ManagedSubscriptionCandidate) bool) bool {
	codex, claude := PresentSubscriptionTokens(ctx, headers)
	callerLogin := pool == subscriptions.ProviderCodex && codex != "" || pool == subscriptions.ProviderClaude && claude != ""
	linkedSpent := LinkedPlanSpent(ctx, pool, now, servesPastQuota)
	if callerLogin {
		return callerLoginSpent && (linkedSpent || !linkedSeatsConnected(ctx, pool))
	}
	return linkedSpent
}

func SessionPlanRecovered(ctx context.Context, pool subscriptions.Provider, now time.Time) bool {
	return linkedSeatsConnected(ctx, pool) && !LinkedPlanSpent(ctx, pool, now, func(ManagedSubscriptionCandidate) bool { return false })
}
