package credentials

import (
	"context"
	"net/http"
	"testing"
	"time"

	"weave-os/router/internal/billing"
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

func TestWeaveCreditsDisabled_SpentWindowKeepsGate(t *testing.T) {
	window := entitlement.SpentWindow{Plan: entitlement.PlanMax, Kind: entitlement.PeriodKindSixHour, ResetsAt: time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC)}
	ctx := entitlement.WithSpentWindow(billing.WithWeaveCreditsDenied(context.Background()), window)

	_, err := ApplyWeaveCreditsPolicy(WithWeaveCreditsFunding(ctx, http.Header{}), map[string]struct{}{providers.ProviderAnthropic: {}})

	require.ErrorIs(t, err, ErrWeaveCreditsDisabled)
	assert.False(t, SubscriptionLaneRefused(err))
	var spent *IncludedAllowanceSpentError
	require.ErrorAs(t, err, &spent)
	assert.Equal(t, window, spent.Window)
}
