package dispatch_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/breaker"
)

func overloadRegistry() *breaker.Registry {
	return breaker.New(breaker.Config{Strikes: 1, Window: time.Minute, OrgConfirmations: 1, RecoveryBase: time.Minute}, nil)
}

func clockedOverloadBreaker() (dispatch.OverloadBreaker, *time.Time) {
	now := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	registry := breaker.New(breaker.Config{Strikes: 1, Window: time.Minute, OrgConfirmations: 1, RecoveryBase: time.Minute}, func() time.Time { return now })
	return dispatch.NewOverloadBreaker(true, registry), &now
}

func anyOverloadedModel(string) bool { return true }

func TestOverloadBreakerWithdrawsModelAfterOverload(t *testing.T) {
	registry := overloadRegistry()
	b := dispatch.NewOverloadBreaker(true, registry)

	b.RecordOutcome(context.Background(), "org-a", "model-a", providers.ProviderAnthropic, false, &providers.UpstreamErrorResponse{Status: dispatch.ProviderOverloadedStatus})

	assert.Contains(t, b.OpenModels(context.Background(), "org-a"), "model-a")
	assert.Empty(t, b.OpenModels(context.Background(), "org-b"))
}

func TestOverloadBreakerIgnoresCommittedAndDisabledFailures(t *testing.T) {
	overloaded := &providers.UpstreamErrorResponse{Status: dispatch.ProviderOverloadedStatus}
	committed := dispatch.NewOverloadBreaker(true, overloadRegistry())
	committed.RecordOutcome(context.Background(), "org-a", "model-a", providers.ProviderAnthropic, true, overloaded)
	assert.Empty(t, committed.OpenModels(context.Background(), "org-a"))

	disabled := dispatch.NewOverloadBreaker(false, overloadRegistry())
	disabled.RecordOutcome(context.Background(), "org-a", "model-a", providers.ProviderAnthropic, false, overloaded)
	assert.Nil(t, disabled.OpenModels(context.Background(), "org-a"))
	assert.False(t, disabled.Armed(context.Background()))
}

func TestOverloadBreakerReadmitsHeldProbeModel(t *testing.T) {
	b := dispatch.NewOverloadBreaker(true, overloadRegistry())
	b.RecordOutcome(context.Background(), "org-a", "model-a", providers.ProviderAnthropic, false, &providers.UpstreamErrorResponse{Status: dispatch.ProviderOverloadedStatus})

	probe := breaker.Probe{Model: "model-a"}
	assert.NotContains(t, b.OpenModels(dispatch.WithOverloadProbe(context.Background(), probe), "org-a"), "model-a")
}

// A shared circuit's probe is resolved by provider-direct outcomes only: an
// answer from the organization's own gateway leaves the circuit open for every
// organization, keeps its recovery time and hands the probe back.
func TestOverloadBreakerGatewayOutcomeLeavesSharedProbeUnresolved(t *testing.T) {
	overloaded := &providers.UpstreamErrorResponse{Status: dispatch.ProviderOverloadedStatus}
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "gateway served"},
		{name: "gateway overloaded", err: overloaded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, now := clockedOverloadBreaker()
			ctx := context.Background()
			b.RecordOutcome(ctx, "org-a", "model-a", providers.ProviderAnthropic, false, overloaded)
			b.RecordOutcome(ctx, "org-b", "model-a", providers.ProviderAnthropic, false, overloaded)
			*now = now.Add(time.Minute)
			probe, _, claimed := b.ClaimProbe(ctx, "org-a", false, anyOverloadedModel)
			require.True(t, claimed)

			b.RecordOutcome(dispatch.WithOverloadProbe(ctx, probe), "org-a", "model-a", providers.ProviderAnthropicGateway, false, tc.err)

			assert.Contains(t, b.OpenModels(ctx, "org-b"), "model-a")
			_, _, reclaimed := b.ClaimProbe(ctx, "org-b", false, anyOverloadedModel)
			assert.True(t, reclaimed, "the probe is free again and the circuit is still due")
		})
	}
}

// A held probe readmits the model only where its own circuit is the one
// withdrawing it: the organization's other open circuit for the model keeps
// it withdrawn.
func TestOverloadBreakerProbeReadmitsOnlyItsOwnCircuit(t *testing.T) {
	b, now := clockedOverloadBreaker()
	ctx := context.Background()
	overloaded := &providers.UpstreamErrorResponse{Status: dispatch.ProviderOverloadedStatus}
	b.RecordOutcome(ctx, "org-a", "model-a", providers.ProviderAnthropic, false, overloaded)
	b.RecordOutcome(ctx, "org-a", "model-a", providers.ProviderAnthropicGateway, false, overloaded)
	*now = now.Add(time.Minute)
	shared, _, sharedClaimed := b.ClaimProbe(ctx, "org-a", false, anyOverloadedModel)
	require.True(t, sharedClaimed)
	own, _, ownClaimed := b.ClaimProbe(ctx, "org-a", true, anyOverloadedModel)
	require.True(t, ownClaimed)

	assert.Contains(t, b.OpenModels(dispatch.WithOverloadProbe(ctx, shared), "org-a"), "model-a", "the gateway circuit is still open")
	assert.Contains(t, b.OpenModels(dispatch.WithOverloadProbe(ctx, own), "org-a"), "model-a", "the shared circuit is still open")
}

func TestRateLimitPolicyCooldownFallsBackToDefault(t *testing.T) {
	assert.Equal(t, time.Duration(dispatch.DefaultRateLimitCooldownSeconds)*time.Second, dispatch.NewRateLimitPolicy(true, 0).Cooldown(context.Background()))
	assert.Equal(t, 10*time.Second, dispatch.NewRateLimitPolicy(true, 10).Cooldown(context.Background()))
	require.True(t, dispatch.NewRateLimitPolicy(true, 10).Transient(context.Background()))
}
