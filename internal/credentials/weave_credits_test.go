package credentials

import (
	"context"
	"net/http"
	"testing"
	"time"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/subscriptions/entitlement"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWeaveCreditsFunding_AllowedLeavesProvidersAlone(t *testing.T) {
	enabled := map[string]struct{}{providers.ProviderOpenAI: {}}
	ctx := WithWeaveCreditsFunding(context.Background(), http.Header{})

	got, err := ApplyWeaveCreditsPolicy(ctx, enabled)

	require.NoError(t, err)
	assert.Equal(t, enabled, got)
	assert.Nil(t, CredentialsFromContext(WithPaidFallbackCredentials(ctx, providers.ProviderOpenAI)))
}

func TestWeaveCreditsDisabled_WrapsSpentWindowPreservingGate(t *testing.T) {
	window := entitlement.SpentWindow{
		Plan:     entitlement.PlanMax,
		Kind:     entitlement.PeriodKindSixHour,
		ResetsAt: time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC),
	}
	ctx := entitlement.WithSpentWindow(billing.WithWeaveCreditsDenied(t.Context()), window)

	var brokerage Brokerage
	_, filterErr := ApplyWeaveCreditsPolicy(
		WithWeaveCreditsFunding(ctx, http.Header{}),
		map[string]struct{}{providers.ProviderAnthropic: {}},
	)
	authErr := brokerage.AuthorizeFunding(ctx, ctx, nil, inference.Target{Provider: providers.ProviderAnthropic, CatalogID: "claude-opus-5"}, "", "")

	for name, err := range map[string]error{
		"ApplyWeaveCreditsPolicy": filterErr,
		"AuthorizeFunding":        authErr,
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, err, ErrWeaveCreditsDisabled)
			assert.False(t, SubscriptionLaneRefused(err))
			var spent *IncludedAllowanceSpentError
			require.ErrorAs(t, err, &spent)
			assert.Equal(t, window, spent.Window)
			assert.Same(t, ErrWeaveCreditsDisabled, spent.OrgGate)
		})
	}
}
