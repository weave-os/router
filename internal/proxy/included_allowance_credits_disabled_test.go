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
			assert.Equal(t, "Your Weave router Max plan's six-hour allowance is used up and your subscription can't serve this turn (rate-limited, or the requested model isn't subscription-covered). Included usage resumes at 00:00 UTC on Mar 15. To keep routing until then, add credits: "+topUpURL, class.Message)
			assert.Equal(t, ingress.DispatchErrorWeaveCreditsDisabled, class.Kind)
			assert.Equal(t, bare.Status, class.Status)
			assert.Equal(t, bare.Refusal, class.Refusal)
			assert.Equal(t, bare.RetryAfter, class.RetryAfter)
			assert.Equal(t, bare.NoClientRetry, class.NoClientRetry)
		})
	}
}

func TestIncludedAllowanceRefusalControlWithoutSpentWindow(t *testing.T) {
	bare, ok := ClassifyDispatchError(credentials.ErrWeaveCreditsDisabled)
	require.True(t, ok)
	for name, err := range creditsDisabledRefusals(billing.WithWeaveCreditsDenied(t.Context())) {
		t.Run(name, func(t *testing.T) {
			assert.Same(t, credentials.ErrWeaveCreditsDisabled, err)
			class, ok := ClassifyDispatchError(err)
			require.True(t, ok)
			assert.Equal(t, bare, class)
		})
	}
}

func TestIncludedAllowanceRefusalWithUndisclosedPoolWindow(t *testing.T) {
	ctx := entitlement.WithSpentWindow(billing.WithWeaveCreditsDenied(t.Context()), entitlement.SpentWindow{})
	for name, err := range creditsDisabledRefusals(ctx) {
		t.Run(name, func(t *testing.T) {
			class, ok := ClassifyDispatchError(err)
			require.True(t, ok)
			assert.Equal(t, ingress.DispatchErrorWeaveCreditsDisabled, class.Kind)
			assert.Equal(t, "Your organization's included Weave router allowance is used up and your subscription can't serve this turn (rate-limited, or the requested model isn't subscription-covered). To keep routing until then, add credits: "+topUpURL, class.Message)
			assert.NotContains(t, class.Message, "Max")
			assert.NotContains(t, class.Message, "resumes at")
		})
	}
}
