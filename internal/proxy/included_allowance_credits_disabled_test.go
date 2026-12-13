package proxy

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/refusal"
	"weave-os/router/internal/subscriptions/entitlement"
)

var spentMaxSixHourWindow = entitlement.SpentWindow{
	Plan:     entitlement.PlanMax,
	Kind:     entitlement.PeriodKindSixHour,
	ResetsAt: time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC),
}

func creditsDisabledRefusals(ctx context.Context) map[string]error {
	var brokerage credentials.Brokerage
	_, filterErr := credentials.ApplyWeaveCreditsPolicy(
		credentials.WithWeaveCreditsFunding(ctx, http.Header{}),
		map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenAI: {}},
	)
	return map[string]error{
		"funding authorization": brokerage.AuthorizeFunding(ctx, ctx, nil, inference.Target{Provider: providers.ProviderAnthropic, CatalogID: "claude-opus-5"}, "", ""),
		"empty candidate set":   filterErr,
	}
}

func TestIncludedAllowanceSpentRefusalWhenWeaveCreditsDisabled(t *testing.T) {
	bare, ok := ClassifyDispatchError(credentials.ErrWeaveCreditsDisabled)
	require.True(t, ok)
	ctx := entitlement.WithSpentWindow(billing.WithWeaveCreditsDenied(t.Context()), spentMaxSixHourWindow)

	for name, err := range creditsDisabledRefusals(ctx) {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, err, credentials.ErrWeaveCreditsDisabled)
			var spent *credentials.IncludedAllowanceSpentError
			require.ErrorAs(t, err, &spent)
			assert.Equal(t, spentMaxSixHourWindow, spent.Window)
			class, ok := ClassifyDispatchError(err)
			require.True(t, ok)
			assert.Equal(t, "Your Weave router Max plan's six-hour allowance is used up. Included usage resumes at 00:00 UTC on Mar 15. No connected provider key or plan can serve this request, and Weave credits are turned off. Connect a provider key or plan, or allow Weave credits in settings. Provider keys: "+refusal.ProvidersURL, class.Message)
			assert.Equal(t, ingress.DispatchErrorWeaveCreditsDisabled, class.Kind)
			assert.Equal(t, bare.Status, class.Status)
			assert.Equal(t, bare.Refusal, class.Refusal)
			assert.Equal(t, bare.RetryAfter, class.RetryAfter)
			assert.Equal(t, bare.NoClientRetry, class.NoClientRetry)
		})
	}
}

func TestIncludedAllowanceRefusalControlWithoutSpentWindow(t *testing.T) {
	for name, err := range creditsDisabledRefusals(billing.WithWeaveCreditsDenied(t.Context())) {
		t.Run(name, func(t *testing.T) {
			assert.Same(t, credentials.ErrWeaveCreditsDisabled, err)
			class, ok := ClassifyDispatchError(err)
			require.True(t, ok)
			assert.Equal(t, ingress.DispatchErrorWeaveCreditsDisabled, class.Kind)
			assert.Equal(t, http.StatusPaymentRequired, class.Status)
			assert.Equal(t, "Weave credits are turned off for your organization, and none of your plans or provider API keys can serve this request. Connect a provider key or plan for this model, or allow Weave credits in settings. Provider keys: "+refusal.ProvidersURL, class.Message)
			require.NotNil(t, class.Refusal)
			assert.Equal(t, "weave_credits_disabled", class.Refusal.Code)
			assert.True(t, class.NoClientRetry)
			assert.False(t, class.RetryAfter)
		})
	}
}
