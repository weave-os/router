package credentials_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/subscriptions"
)

func TestPlanProvidersListOnlyPlansThatCanServeNow(t *testing.T) {
	now := time.Now()
	resetAt := now.Add(time.Hour)
	claudeSeat := func(state auth.SubscriptionAccountState) context.Context {
		return credentials.WithManagedSubscriptionCandidates(credentials.WithManagedSubscriptionUsage(context.Background()), []*auth.SubscriptionAccount{
			{ID: "claude-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: state, CooldownUntil: &resetAt},
		})
	}
	unavailable := claudeSeat(auth.SubscriptionAccountStateActive)
	credentials.MarkSubscriptionPoolUnavailable(unavailable, subscriptions.ProviderClaude, now)
	anthropicOnly := map[string]struct{}{providers.ProviderAnthropic: {}}
	for _, tc := range []struct {
		name     string
		ctx      context.Context
		excluded map[string]struct{}
		want     map[string]struct{}
	}{
		{name: "an active linked seat serves", ctx: claudeSeat(auth.SubscriptionAccountStateActive), want: anthropicOnly},
		{name: "an exhausted linked seat does not serve", ctx: claudeSeat(auth.SubscriptionAccountStateExhausted), want: map[string]struct{}{}},
		{name: "a pool that just failed on capacity does not serve", ctx: unavailable, want: map[string]struct{}{}},
		{name: "an excluded plan provider does not serve", ctx: claudeSeat(auth.SubscriptionAccountStateActive), excluded: anthropicOnly, want: map[string]struct{}{}},
		{name: "a caller's own plan login serves", ctx: context.WithValue(context.Background(), credentials.AnthropicSubscriptionContextKey{}, "sk-ant-oat01-synthetic"), want: anthropicOnly},
		{name: "no plan serves nothing", ctx: context.Background(), want: map[string]struct{}{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			broker := &credentials.Brokerage{}
			require.Equal(t, tc.want, broker.PlanProviders(tc.ctx, tc.excluded))
		})
	}
}
