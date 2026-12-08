package credentials_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/subscriptions"
)

func TestLinkedPlanSpentCountsThisTurnsQuotaProof(t *testing.T) {
	now := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	ctx := credentials.WithManagedSubscriptionCandidates(credentials.WithManagedSubscriptionUsage(context.Background()), []*auth.SubscriptionAccount{
		{ID: "claude-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateActive},
	})
	noOverage := func(credentials.ManagedSubscriptionCandidate) bool { return false }
	require.False(t, credentials.LinkedPlanSpent(ctx, subscriptions.ProviderClaude, now, noOverage))

	credentials.RecordManagedQuotaProof(ctx, "claude-seat", now.Add(time.Hour))
	require.True(t, credentials.LinkedPlanSpent(ctx, subscriptions.ProviderClaude, now, noOverage), "a seat that ran out during this turn spends the plan")
	require.False(t, credentials.LinkedPlanSpent(ctx, subscriptions.ProviderClaude, now, func(credentials.ManagedSubscriptionCandidate) bool { return true }), "an overage seat keeps the plan")
}
