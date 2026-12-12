package proxy

import (
	"context"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/subscriptionlane"
)

type paidFallbackObservation struct {
	observed bool
	on       subscriptionlane.BindingEvent
}

func stepPaidFallbackBinding(observations ...paidFallbackObservation) subscriptionlane.Binding {
	binding := subscriptionlane.Unbound
	for _, observation := range observations {
		if observation.observed {
			binding, _ = subscriptionlane.StepBinding(binding, observation.on)
		}
	}
	return binding
}

func paidFallbackBinding(ctx context.Context) subscriptionlane.Binding {
	enterpriseSeat := credentials.ClaudeEnterpriseTurn(ctx)
	return stepPaidFallbackBinding(
		paidFallbackObservation{subscriptionStateModelsEnabled(ctx), subscriptionlane.IncludedLaneEntered},
		paidFallbackObservation{credentials.SubscriptionAPIOnly(ctx), subscriptionlane.IncludedLaneExhausted},
		paidFallbackObservation{enterpriseSeat, subscriptionlane.EnterpriseSeatBound},
		paidFallbackObservation{enterpriseSeat && credentials.ClaudeEnterpriseCapRescue(ctx), subscriptionlane.EnterpriseCapRefused},
		paidFallbackObservation{credentials.PickedModelOnOwnPlan(ctx), subscriptionlane.OwnPlanPicked},
		paidFallbackObservation{credentials.SubscriptionAttemptOnly(ctx), subscriptionlane.SubscriptionAttemptStarted},
	)
}

func paidFallbackBindingForModel(ctx context.Context, model string) subscriptionlane.Binding {
	includedLane := subscriptionStateModelsEnabled(ctx)
	_, exhaustedSetModel := candidates.ModelSet(installationSubscriptionModelsWhenInactiveFromContext(ctx))[model]
	return stepPaidFallbackBinding(
		paidFallbackObservation{includedLane, subscriptionlane.IncludedLaneEntered},
		paidFallbackObservation{includedLane && (credentials.SubscriptionAPIOnly(ctx) || exhaustedSetModel), subscriptionlane.IncludedLaneExhausted},
		paidFallbackObservation{credentials.ClaudeEnterpriseTarget(ctx, inference.Target{CatalogID: model}), subscriptionlane.EnterpriseSeatBound},
		paidFallbackObservation{credentials.PickedModelOnOwnPlan(ctx), subscriptionlane.OwnPlanPicked},
		paidFallbackObservation{credentials.SubscriptionAttemptOnly(ctx), subscriptionlane.SubscriptionAttemptStarted},
	)
}

func servingEvent(creds *requestcontext.Credentials) subscriptionlane.Event {
	switch {
	case creds != nil && creds.OAuth:
		return subscriptionlane.SubscriptionServed
	case credentials.CustomerKeyFunded(creds):
		return subscriptionlane.CustomerKeyServed
	default:
		return subscriptionlane.OrganizationCreditsServed
	}
}

func paidFallbackEvent(customerKey *requestcontext.Credentials) subscriptionlane.Event {
	if customerKey != nil {
		return subscriptionlane.CustomerKeyServed
	}
	return subscriptionlane.OrganizationCreditsServed
}

func servingCommitted(ctx context.Context, binding subscriptionlane.Binding, on subscriptionlane.Event) bool {
	_, committed := subscriptionlane.Commit(billing.SubscriptionLaneFromContext(ctx), binding, on)
	return committed
}

func withSubscriptionAttempt(ctx context.Context) context.Context {
	return context.WithValue(ctx, credentials.SubscriptionOnlyAttemptKey{}, true)
}

func withoutPlanPriority(req router.Request) router.Request {
	req.PlanProviders = nil
	return req
}

func withIncludedLaneExhausted(ctx context.Context) context.Context {
	ctx = context.WithValue(billing.ReleaseLinkedFirst(ctx), credentials.SubscriptionAPIOnlyKey{}, true)
	return credentials.WithSuppressedClaudeSubscription(credentials.WithSuppressedCodexSubscription(ctx))
}
