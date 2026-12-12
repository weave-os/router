package proxy

import (
	"context"
	"log/slog"
	"net/http"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/telemetry/spans"
	"weave-os/router/internal/translate"
)

func usageBypassReroutable(ctx context.Context, brokerage *credentials.Brokerage, proxyErr error) bool {
	if providers.IsRetryable(proxyErr) && credentials.BypassMayReroute(ctx, proxyErr) {
		return true
	}
	return !credentials.ClaudeEnterpriseOnly(ctx) &&
		(credentials.AnthropicSubscriptionModelRejected(proxyErr) || credentials.AnthropicSubscriptionThirdPartyRefused(proxyErr)) &&
		brokerage.AnthropicFallbackKeyAvailable(ctx) &&
		(!billing.SubscriptionOnlyFromContext(ctx) || credentials.LinkedFirst(ctx))
}

type usageBypassFallThrough struct {
	s              *Service
	log            *slog.Logger
	strategy       router.Strategy
	env            *translate.RequestEnvelope
	facts          requestcontext.RequestFacts
	requestedModel string
	req            router.Request
	header         http.Header
}

func (f usageBypassFallThrough) reroute(ctx context.Context, routeRes *routingpolicy.TurnRoute) (context.Context, error) {
	ctx, linkedSubscriptionRetry, err := f.s.credentials.RetryAfterSubscriptionOnlyBypass(ctx, f.log, f.facts.RequestID, f.facts.ExternalID, routeRes.Decision, credentials.ManagedSubscriptionCanServe)
	if err != nil {
		return ctx, err
	}
	reloadUsageBypassSession(ctx, f.s, f.strategy, f.env, f.facts.APIKeyID, f.requestedModel, routeRes)
	routeRes.UsageBypass = false
	if linkedSubscriptionRetry {
		return ctx, nil
	}
	return ctx, rerouteAfterUsageBypass(ctx, f.s, f.log, f.strategy, f.req, f.header, routeRes)
}

func reloadUsageBypassSession(ctx context.Context, s *Service, strategy router.Strategy, env *translate.RequestEnvelope, apiKeyID, model string, routeRes *routingpolicy.TurnRoute) {
	if s.pinStore == nil || isUnpinnedScoredTurn(routeRes.TurnType) {
		return
	}
	sessionKey := deriveSessionKeyForRequest(ctx, env, apiKeyID)
	role := roleForTier(catalog.TierFor(model))
	sessionPins := routingpolicy.NewSessionPins(s.pinStore, s.clock.Now, strategy)
	pin, _ := sessionPins.Load(ctx, sessionKey, role)
	routeRes.SessionKey = sessionKey
	applySwitchHistory(routeRes, pin, loadSwitchHistory(ctx, s.strategyPorts, sessionPins, sessionKey, role), routingpolicy.NewForceModelPins(s.pinStore, s.clock.Now).LoadHistory(ctx, sessionKey, role))
}

func rerouteAfterUsageBypass(ctx context.Context, s *Service, log *slog.Logger, strategy router.Strategy, req router.Request, header http.Header, routeRes *routingpolicy.TurnRoute) error {
	rerouteCtx, rerouteSpan := spans.StartRoutingSpan(ctx, strategy, req)
	decision, err := s.routeFor(rerouteCtx, strategy, req)
	spans.FinishRoutingSpan(rerouteSpan, decision, err)
	if err != nil {
		log.Error("Reroute after usage-bypass failure failed", "err", err)
		return err
	}
	routeRes.Decision, routeRes.UserForced = decision, false
	routeRes.Fresh = decision
	preferCustomerKeyProvider(ctx, log, header, req.PlanProviders, routeRes, nil)
	return nil
}
