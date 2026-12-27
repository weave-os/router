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

func TestCallerLoginRunningOutLeavesRecoveringLinkedSeats(t *testing.T) {
	now := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	cooling := now.Add(10 * time.Minute)
	seats := func(accounts ...*auth.SubscriptionAccount) context.Context {
		return credentials.WithManagedSubscriptionCandidates(credentials.WithManagedSubscriptionUsage(context.Background()), accounts)
	}
	coolingSeat := &auth.SubscriptionAccount{ID: "claude-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateCooldown, CooldownUntil: &cooling}
	callerLogin := http.Header{"Authorization": {"Bearer sk-ant-oat01-caller"}}
	noOverage := func(credentials.ManagedSubscriptionCandidate) bool { return false }

	require.False(t, credentials.SessionPlanSpent(seats(coolingSeat), callerLogin, subscriptions.ProviderClaude, now, true, noOverage),
		"the caller's own login running out leaves linked seats that are only cooling down")
	require.True(t, credentials.SessionPlanSpent(seats(), callerLogin, subscriptions.ProviderClaude, now, true, noOverage),
		"with no linked seat, the caller's spent login is the whole plan")
	require.False(t, credentials.SessionPlanSpent(seats(coolingSeat), http.Header{}, subscriptions.ProviderClaude, now, true, noOverage),
		"one linked seat failing leaves no plan while a sibling seat is only cooling down")
	spentSeat := &auth.SubscriptionAccount{ID: "claude-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &cooling}
	require.True(t, credentials.SessionPlanSpent(seats(spentSeat), http.Header{}, subscriptions.ProviderClaude, now, false, noOverage),
		"a spent linked plan is left when the caller brings no login")
}

func TestOnlyAKnownEnterpriseSeatCarriesOverageAfterAFailure(t *testing.T) {
	ctx := context.Background()
	require.True(t, credentials.ClaudeSeatCarriesOverage(ctx, providers.SubscriptionPlanEnterprise))
	require.False(t, credentials.ClaudeSeatCarriesOverage(ctx, providers.SubscriptionPlanUnknown))
	require.False(t, credentials.ClaudeSeatCarriesOverage(ctx, providers.SubscriptionPlanMax))
}

func TestExhaustedSeatWithoutAResetTimeIsNotASpentPlan(t *testing.T) {
	now := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	ctx := credentials.WithManagedSubscriptionCandidates(credentials.WithManagedSubscriptionUsage(context.Background()), []*auth.SubscriptionAccount{
		{ID: "claude-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateExhausted},
	})
	require.False(t, credentials.LinkedPlanSpent(ctx, subscriptions.ProviderClaude, now, func(credentials.ManagedSubscriptionCandidate) bool { return false }),
		"an exhausted seat with no reset is not counted as spent for the session ledger")
}

func TestUnknownEnrollmentDefersLeavingACallerLoginPlan(t *testing.T) {
	now := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	ctx := context.WithValue(credentials.WithManagedSubscriptionUsage(context.Background()), credentials.ManagedSubscriptionEnrollmentUnavailableContextKey{}, true)
	callerLogin := http.Header{"Authorization": {"Bearer sk-ant-oat01-caller"}}
	require.False(t, credentials.SessionPlanSpent(ctx, callerLogin, subscriptions.ProviderClaude, now, true, func(credentials.ManagedSubscriptionCandidate) bool { return false }),
		"a linked seat may still serve when enrollment could not be read")
}

func TestLinkedSeatQuotaFailureDoesNotSpendAnUntriedCallerLogin(t *testing.T) {
	now := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	ctx := credentials.WithManagedSubscriptionCandidates(credentials.WithManagedSubscriptionUsage(context.Background()), []*auth.SubscriptionAccount{
		{ID: "claude-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateActive},
	})
	credentials.RecordManagedQuotaProof(ctx, "claude-seat", now.Add(time.Hour))
	callerLogin := http.Header{"Authorization": {"Bearer sk-ant-oat01-caller"}}
	require.False(t, credentials.SessionPlanSpent(ctx, callerLogin, subscriptions.ProviderClaude, now, true, func(credentials.ManagedSubscriptionCandidate) bool { return false }),
		"the 429 came from the linked seat, so the caller's own login may still serve")
}

func TestEarliestSpentSeatResetSkipsDisconnectedSeats(t *testing.T) {
	now := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	soon, later := now.Add(time.Hour), now.Add(5*time.Hour)
	ctx := credentials.WithManagedSubscriptionCandidates(credentials.WithManagedSubscriptionUsage(context.Background()), []*auth.SubscriptionAccount{
		{ID: "reconnect-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateReconnectRequired, CooldownUntil: &soon},
		{ID: "disabled-seat", Provider: auth.SubscriptionProviderClaude, Enabled: false, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &soon},
		{ID: "spent-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &later},
	})
	require.Equal(t, later, credentials.EarliestSpentSeatReset(ctx, subscriptions.ProviderClaude, now))
}

func TestLinkedPoolExhaustedMarksMixedInTurnQuotaAndThrottle(t *testing.T) {
	now := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	ctx := credentials.WithManagedSubscriptionCandidates(credentials.WithManagedSubscriptionUsage(context.Background()), []*auth.SubscriptionAccount{
		{ID: "claude-spent-now", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateActive},
		{ID: "claude-throttled-now", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateActive},
	})
	credentials.RecordManagedQuotaProof(ctx, "claude-spent-now", now.Add(time.Hour))
	require.NotErrorIs(t, credentials.LinkedPoolExhausted(ctx, subscriptions.ProviderClaude, now), credentials.ErrLinkedSeatsThrottled,
		"an untouched active sibling still keeps the pool usable")
	require.NotErrorIs(t, credentials.LinkedPoolExhausted(ctx, subscriptions.ProviderClaude, now), credentials.ErrLinkedSeatsUnusable)

	credentials.RecordManagedThrottle(ctx, "claude-throttled-now", now.Add(time.Minute))
	require.ErrorIs(t, credentials.LinkedPoolExhausted(ctx, subscriptions.ProviderClaude, now), credentials.ErrLinkedSeatsThrottled,
		"a turn that exhausts one seat and throttles the remaining seat marks the pool throttled")
}
