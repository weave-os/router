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

	assert.Contains(t, b.OpenModels(context.Background(), "org-a", false), "model-a")
	assert.Empty(t, b.OpenModels(context.Background(), "org-b", false))
}

func TestOverloadBreakerIgnoresCommittedAndDisabledFailures(t *testing.T) {
	overloaded := &providers.UpstreamErrorResponse{Status: dispatch.ProviderOverloadedStatus}
	committed := dispatch.NewOverloadBreaker(true, overloadRegistry())
	committed.RecordOutcome(context.Background(), "org-a", "model-a", providers.ProviderAnthropic, true, overloaded)
	assert.Empty(t, committed.OpenModels(context.Background(), "org-a", false))

	disabled := dispatch.NewOverloadBreaker(false, overloadRegistry())
	disabled.RecordOutcome(context.Background(), "org-a", "model-a", providers.ProviderAnthropic, false, overloaded)
	assert.Nil(t, disabled.OpenModels(context.Background(), "org-a", false))
	assert.False(t, disabled.Armed(context.Background()))
}

func TestOverloadBreakerReadmitsHeldProbeModel(t *testing.T) {
	b := dispatch.NewOverloadBreaker(true, overloadRegistry())
	b.RecordOutcome(context.Background(), "org-a", "model-a", providers.ProviderAnthropic, false, &providers.UpstreamErrorResponse{Status: dispatch.ProviderOverloadedStatus})

	probe := breaker.Probe{Model: "model-a"}
	assert.NotContains(t, b.OpenModels(dispatch.WithOverloadProbe(context.Background(), probe), "org-a", false), "model-a")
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

			assert.Contains(t, b.OpenModels(ctx, "org-b", false), "model-a")
			_, _, reclaimed := b.ClaimProbe(ctx, "org-b", false, anyOverloadedModel)
			assert.True(t, reclaimed, "the probe is free again and the circuit is still due")
		})
	}
}

// An organization with both of its circuits open for a model recovers each
// through its own traffic: a held probe readmits the model for requests in its
// circuit's domain only, and resolving one circuit leaves the other.
func TestOverloadBreakerDualOpenCircuitsRecoverIndependently(t *testing.T) {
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
	direct, gateway := dispatch.WithOverloadProbe(ctx, shared), dispatch.WithOverloadProbe(ctx, own)

	assert.NotContains(t, b.OpenModels(direct, "org-a", false), "model-a", "the shared probe readmits its provider-direct request")
	assert.NotContains(t, b.OpenModels(gateway, "org-a", true), "model-a", "the gateway probe readmits its gateway request")
	assert.Contains(t, b.OpenModels(direct, "org-a", true), "model-a", "a shared probe does not lift the gateway circuit")
	assert.Contains(t, b.OpenModels(gateway, "org-a", false), "model-a", "a gateway probe does not lift the shared circuit")

	b.RecordOutcome(gateway, "org-a", "model-a", providers.ProviderAnthropicGateway, false, nil)
	assert.Empty(t, b.OpenModels(ctx, "org-a", true), "the gateway circuit closed")
	assert.Contains(t, b.OpenModels(ctx, "org-a", false), "model-a", "the shared circuit is still open")

	b.RecordOutcome(direct, "org-a", "model-a", providers.ProviderAnthropic, false, nil)
	assert.Empty(t, b.OpenModels(ctx, "org-a", false))
}

func TestRateLimitPolicyCooldownFallsBackToDefault(t *testing.T) {
	assert.Equal(t, time.Duration(dispatch.DefaultRateLimitCooldownSeconds)*time.Second, dispatch.NewRateLimitPolicy(true, 0).Cooldown(context.Background()))
	assert.Equal(t, 10*time.Second, dispatch.NewRateLimitPolicy(true, 10).Cooldown(context.Background()))
	require.True(t, dispatch.NewRateLimitPolicy(true, 10).Transient(context.Background()))
}
