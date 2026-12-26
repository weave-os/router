package proxy

import (
	"context"
	"net/http"
	"testing"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptions/entitlement"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClassifyDispatchError_MissingCallerSubscriberOnSubscriberPlanNamesMemberIdentity(t *testing.T) {
	for _, plan := range []entitlement.Plan{entitlement.PlanMax, entitlement.PlanBoost} {
		t.Run(string(plan), func(t *testing.T) {
			ctx := entitlement.WithCallerSubscriber(entitlement.WithProductScope(context.Background(), plan), "")
			err := credentials.WeaveCreditsRefusal(ctx)

			require.ErrorIs(t, err, credentials.ErrWeaveCreditsDisabled)
			class, ok := ClassifyDispatchError(err)
			require.True(t, ok)
			assert.Equal(t, ingress.DispatchErrorWeaveCreditsDisabled, class.Kind)
			assert.Equal(t, http.StatusPaymentRequired, class.Status)
			require.NotNil(t, class.Refusal)
			assert.Equal(t, "weave_credits_disabled", class.Refusal.Code)
			assert.Contains(t, class.Message, "X-Weave-User-Email")
			assert.Contains(t, class.Message, "personal router key")
		})
	}
}

func TestClassifyDispatchError_MissingCallerSubscriberOnSubscriptionLaneNamesMemberIdentity(t *testing.T) {
	for _, plan := range []entitlement.Plan{entitlement.PlanMax, entitlement.PlanBoost} {
		t.Run(string(plan), func(t *testing.T) {
			ctx := entitlement.WithCallerSubscriber(entitlement.WithProductScope(context.Background(), plan), "")
			err := credentials.SubscriptionOnlyUnavailable(ctx)

			require.ErrorIs(t, err, credentials.ErrWeaveCreditsDisabled)
			var missing *credentials.MissingSubscriberAllowanceError
			require.ErrorAs(t, err, &missing)
			class, ok := ClassifyDispatchError(err)
			require.True(t, ok)
			assert.Equal(t, ingress.DispatchErrorWeaveCreditsDisabled, class.Kind)
			assert.Equal(t, http.StatusPaymentRequired, class.Status)
			require.NotNil(t, class.Refusal)
			assert.Equal(t, "weave_credits_disabled", class.Refusal.Code)
			assert.Contains(t, class.Message, "X-Weave-User-Email")
			assert.Contains(t, class.Message, "personal router key")
		})
	}
}

func TestReachableForcedBinding_MissingCallerSubscriberExplainsMemberIdentity(t *testing.T) {
	for _, plan := range []entitlement.Plan{entitlement.PlanMax, entitlement.PlanBoost} {
		t.Run(string(plan), func(t *testing.T) {
			svc := withHMMPorts(NewService(nil, dispatch.NewClients(map[string]providers.Client{
				providers.ProviderAnthropic: &panicOnCallProvider{},
			}), nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
				WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic))
			fundingHeaders := http.Header{}
			fundingHeaders.Set(requestcontext.CloudCodeAuthorizationHeader, "Bearer synthetic-google-sub")
			ctx := billing.WithWeaveCreditsDenied(context.Background())
			ctx = entitlement.WithProductScope(ctx, plan)
			ctx = entitlement.WithCallerSubscriber(ctx, "")
			ctx = credentials.WithWeaveCreditsFunding(ctx, fundingHeaders)
			force := forceModelResolver{s: svc, surface: providers.ProviderOpenAI, headers: http.Header{}}

			const model = "synthetic-open-model"
			_, perModel := svc.forcedModelBinding(ctx, model, providers.ProviderGoogle)
			require.Nil(t, perModel)
			_, refusal := force.reachableForcedBinding(ctx, model, providers.ProviderGoogle)

			require.NotNil(t, refusal)
			require.True(t, refusal.CreditsDisabled)
			err := error(refusal)
			require.ErrorIs(t, err, credentials.ErrWeaveCreditsDisabled)
			class, ok := ClassifyDispatchError(err)
			require.True(t, ok)
			assert.Equal(t, ingress.DispatchErrorWeaveCreditsDisabled, class.Kind)
			assert.Equal(t, http.StatusPaymentRequired, class.Status)
			assert.Contains(t, class.Message, "X-Weave-User-Email")
			assert.Contains(t, class.Message, "personal router key")
		})
	}
}
