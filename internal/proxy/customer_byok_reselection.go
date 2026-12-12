package proxy

import (
	"context"
	"log/slog"
	"maps"
	"net/http"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"
)

type suppressedSubscriptionTurn struct {
	log        *slog.Logger
	headers    http.Header
	respHeader http.Header
	routeRes   *routingpolicy.TurnRoute
	decision   *router.Decision
	opts       *translate.EmitOptions
	actPricing *catalog.Pricing
}

func applySuppressedClaudeSubscription(ctx context.Context, s *Service, turn *suppressedSubscriptionTurn) context.Context {
	if !s.claudeSubscriptionExhausted(ctx, turn.headers) {
		return ctx
	}
	return applySuppressedSubscription(ctx, s, turn, credentials.WithSuppressedClaudeSubscription, claudeSubscriptionReconnectNudge)
}

func applySuppressedCodexSubscription(ctx context.Context, s *Service, turn *suppressedSubscriptionTurn) context.Context {
	if !s.codexSubscriptionExhausted(ctx, turn.headers) {
		return ctx
	}
	return applySuppressedSubscription(ctx, s, turn, credentials.WithSuppressedCodexSubscription, codexSubscriptionReconnectNudge)
}

func applySuppressedSubscription(
	ctx context.Context,
	s *Service,
	turn *suppressedSubscriptionTurn,
	suppress func(context.Context) context.Context,
	nudge func(context.Context, http.Header, *usage.Observer) string,
) context.Context {
	ctx = suppress(ctx)
	checkProvider := func(provider string) error {
		_, err := s.provider(provider)
		return err
	}
	preferCustomerKeyProvider(ctx, turn.log, turn.headers, turn.routeRes, checkProvider)
	if turn.routeRes.Decision.Provider != turn.decision.Provider {
		*turn.decision = turn.routeRes.Decision
		turn.opts.TargetProvider = turn.decision.Provider
		setDecisionHeaders(turn.respHeader, *turn.decision)
		if p, ok := servedPricing(turn.decision.Provider, turn.decision.Model, false); ok {
			*turn.actPricing = p
		}
	}
	return withExhaustedPlanReconnectNudge(ctx, nudge(ctx, turn.headers, s.credentials.UsageObserver), &s.credentials, turn.decision.Provider, turn.decision.Model)
}

func dispatchPaidLaneTarget(
	ctx context.Context,
	paidCtx context.Context,
	s *Service,
	enabledProviders map[string]struct{},
	in dispatch.FailoverInputs,
	target router.Decision,
	hasFixedTarget bool,
) (int, error) {
	if !hasFixedTarget && !openRouterOverflowEnabled(paidCtx) && (target.Metadata == nil || !target.Metadata.PolicyPinHonoured) {
		enabled := maps.Clone(enabledProviders)
		for excluded := range s.excludedProvidersForRequest(paidCtx) {
			delete(enabled, excluded)
		}
		if provider, ok := credentials.CustomerKeyProvider(paidCtx, in.SubscriptionStateHeaders, target.Model, target.Provider, enabled, preferredProviderForRequest(paidCtx)); ok {
			if _, err := s.provider(provider); err == nil {
				observability.FromContext(paidCtx).Info("Routing paid-lane model to customer BYOK provider", "model", target.Model, "routed_provider", target.Provider, "provider", provider)
				target.Provider = provider
			}
		}
	}
	observability.FromContext(ctx).Info("Included subscription targets unavailable; using exhausted model set", "model", target.Model, "provider", target.Provider)
	return s.dispatchSubscriptionStateTarget(paidCtx, in, target, false)
}
