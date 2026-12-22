package credentials_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptions"
)

type idleSeatLeaser struct{}

func (idleSeatLeaser) Lease(context.Context, auth.SubscriptionOwner, subscriptions.Provider, string) (subscriptions.Lease, bool, error) {
	return subscriptions.Lease{}, false, nil
}

func (idleSeatLeaser) Cooldown(context.Context, auth.SubscriptionOwner, subscriptions.Provider, string, time.Time) error {
	return nil
}

func (idleSeatLeaser) Disable(context.Context, auth.SubscriptionOwner, subscriptions.Provider, string) error {
	return nil
}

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
	clientAppSeat := requestcontext.WithClientIdentity(claudeSeat(auth.SubscriptionAccountStateActive), requestcontext.ClientIdentity{ClientApp: "synthetic-agent"})
	codexLogin := http.Header{"Authorization": {"Bearer synthetic-codex-login"}, requestcontext.ChatGPTAccountIDHeader: {"synthetic-account"}}
	for _, tc := range []struct {
		name     string
		ctx      context.Context
		headers  http.Header
		excluded map[string]struct{}
		noLeaser bool
		denyApp  bool
		want     map[string]struct{}
	}{
		{name: "an active linked seat serves", ctx: claudeSeat(auth.SubscriptionAccountStateActive), want: anthropicOnly},
		{name: "an exhausted linked seat does not serve", ctx: claudeSeat(auth.SubscriptionAccountStateExhausted), want: map[string]struct{}{}},
		{name: "a pool that just failed on capacity does not serve", ctx: unavailable, want: map[string]struct{}{}},
		{name: "an excluded plan provider does not serve", ctx: claudeSeat(auth.SubscriptionAccountStateActive), excluded: anthropicOnly, want: map[string]struct{}{}},
		{name: "a caller's own plan login serves", ctx: context.WithValue(context.Background(), credentials.AnthropicSubscriptionContextKey{}, "sk-ant-oat01-synthetic"), want: anthropicOnly},
		{name: "a caller's plan login sent in headers serves", ctx: context.Background(), headers: http.Header{"Authorization": {"Bearer sk-ant-oat01-synthetic"}}, want: anthropicOnly},
		{name: "a linked seat without a seat leaser does not serve", ctx: claudeSeat(auth.SubscriptionAccountStateActive), noLeaser: true, want: map[string]struct{}{}},
		{name: "a linked seat refused for this client app does not serve", ctx: clientAppSeat, denyApp: true, want: map[string]struct{}{}},
		{name: "a Codex login on the chat endpoint does not serve", ctx: credentials.WithCodexChatEndpoint(context.Background()), headers: codexLogin, want: map[string]struct{}{}},
		{name: "no plan serves nothing", ctx: context.Background(), want: map[string]struct{}{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			broker := &credentials.Brokerage{ManagedSubscriptions: idleSeatLeaser{}}
			if tc.noLeaser {
				broker.ManagedSubscriptions = nil
			}
			if tc.denyApp {
				broker.SubscriptionModels.DenyManagedClientApp("claude-seat", providers.ProviderAnthropic, "synthetic-agent", now.Add(time.Hour))
			}
			require.Equal(t, tc.want, broker.PlanProviders(tc.ctx, tc.headers, tc.excluded))
		})
	}
}
