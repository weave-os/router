package proxy

import (
	"context"
	"errors"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"
)

func serveChatTurn(ctx context.Context, routeRes *routingpolicy.TurnRoute, turn *chatTurnDispatch) (context.Context, error) {
	if routeRes.UsageBypass && routeRes.Decision.Provider == providers.ProviderAnthropic {
		bypass := *turn
		bypass.usageBypass = true
		bypassCtx, err := serveChatDecision(ctx, routeRes, &bypass)
		if !errors.Is(err, errBypassRetryable) {
			bypass.firePolicyShadow(ctx)
			bypass.recordDecision(ctx)
			return bypassCtx, err
		}
		ctx, err = usageBypassFallThrough{
			s: turn.s, log: turn.log, strategy: turn.strategy, env: turn.env, facts: turn.facts,
			requestedModel: turn.feats.Model, req: turn.routeRequest, header: turn.r.Header,
		}.reroute(ctx, routeRes)
		if err != nil {
			return ctx, err
		}
	}
	return serveChatDecision(ctx, routeRes, turn)
}

func serveChatDecision(ctx context.Context, routeRes *routingpolicy.TurnRoute, t *chatTurnDispatch) (context.Context, error) {
	s, r := t.s, t.r
	routeRes.SuggestionMode = r.Header.Get("x-weave-suggestion-mode") == "true"
	t.routeRes, t.decision = *routeRes, routeRes.Decision
	if !t.usageBypass {
		t.firePolicyShadow(ctx)
	}
	t.tt, t.stickyHit, t.pinTier, t.pinAgeSec = routeRes.TurnType, routeRes.StickyHit, routeRes.PinTier, routeRes.PinAgeSec
	logPlannerOutcome(ctx, s.strategyPorts, *routeRes)

	credentialCtx := credentials.ResolveAndInjectCredentials(ctx, t.decision.Provider, t.decision.Model, r.Header)

	if _, err := s.provider(t.decision.Provider); err != nil {
		return ctx, err
	}

	setDecisionHeaders(t.w.Header(), t.decision)
	setContextEstimateHeaders(t.w.Header(), t.env.ContextOverflowTokenEstimate(), t.outputReserveOAI)
	s.setFeedbackLinkHeader(ctx, t.w, t.facts.InstallationID, t.facts.ExternalID, t.facts.RequestID, auth.UserIDFrom(ctx))

	t.reqPricing, _ = catalog.PrimaryPriceFor(s.baselineFor(ctx, t.feats.Model))
	t.actPricing, _ = servedPricing(t.decision.Provider, t.decision.Model, false)
	t.decidedAt = s.clock.Now()
	if !t.usageBypass {
		t.recordDecision(ctx)
	}

	t.opts = translate.EmitOptions{
		TargetModel:              t.decision.Model,
		TargetProvider:           t.decision.Provider,
		Capabilities:             router.Lookup(t.decision.Model),
		IncludeStreamUsage:       s.usageRequired(),
		SessionAffinity:          sessionAffinityHint(routeRes.SessionKey),
		EnableServerSideFallback: s.rescueConfig.AnthropicServerSideFallbackEnabled(ctx),
		StripThinkingHistory:     routeRes.StripsAllThinkingHistory(),
		EnableExtendedContext:    shouldEnableExtendedContext(t.env.FullTokenEstimate(), t.outputReserveOAI),
	}
	t.effortServed = s.resolveEffort(ctx, t.decision, t.opts.Capabilities, routeRes.EscalateEffort)
	t.effortServed.Apply(&t.opts)

	if s.codexSubscriptionExhausted(ctx, r.Header) {
		ctx = credentials.WithSuppressedCodexSubscription(ctx)
		ctx = withExhaustedPlanReconnectNudge(ctx, codexSubscriptionReconnectNudge(ctx, r.Header, s.credentials.UsageObserver), &s.credentials, t.decision.Provider, t.decision.Model)
	}
	ctx, err := selectChatEndpoint(ctx, t)
	if err != nil {
		return ctx, err
	}
	t.opts.FastMode = fastModeForAttempt(ctx, t.decision.Model, t.decision.Provider)
	return dispatchChatTurn(ctx, credentialCtx, t)
}

func selectChatEndpoint(ctx context.Context, t *chatTurnDispatch) (context.Context, error) {
	s, r, decision := t.s, t.r, t.decision
	resolvedCtx := s.resolveCredentials(ctx, decision.Provider, decision.Model, r.Header)
	t.responsesEndpointKey = requestcontext.EffectiveBaseURL(resolvedCtx, decision.Provider)
	t.openAIResponsesEndpoint = len(t.responsesBody) > 0
	if !t.openAIResponsesEndpoint && decision.Provider == providers.ProviderOpenAI {
		t.openAIResponsesEndpoint = translate.UseOpenAIResponsesAPI(translate.ResponsesRoute{
			Provider:       decision.Provider,
			Capabilities:   t.opts.Capabilities,
			HasTools:       t.feats.HasTools,
			ChatOnlyParams: t.env.RequiresChatCompletionsParams(t.opts.Capabilities),
			Broad:          s.ingress.ResponsesBroad(ctx),
		}) && !s.engine.GatewayCaps().LacksResponses(t.responsesEndpointKey)
		if !t.env.RequiresChatCompletionsParams(t.opts.Capabilities) && !s.engine.GatewayCaps().LacksResponses(t.responsesEndpointKey) && s.supportsSubscriptionTransport(decision.Provider) &&
			(credentials.ServedOnCodexSubscription(resolvedCtx) || credentials.ManagedSubscriptionCanServe(ctx, decision.Provider, decision.Model)) {
			t.openAIResponsesEndpoint = true
		}
	}
	endpointCtx, endpointErr := s.avoidCodexOnChatEndpoint(ctx, decision.Provider, decision.Model, t.openAIResponsesEndpoint, r.Header)
	if endpointErr != nil {
		return ctx, endpointErr
	}
	if credentials.CodexChatEndpoint(endpointCtx) {
		return s.resolveCredentials(endpointCtx, decision.Provider, decision.Model, r.Header), nil
	}
	return resolvedCtx, nil
}

func (t *chatTurnDispatch) firePolicyShadow(ctx context.Context) {
	t.s.firePolicyShadowForServingDecision(ctx, t.strategy, t.decision, t.routeRequest)
}

func (t *chatTurnDispatch) recordDecision(ctx context.Context) {
	if t.decidedAt.IsZero() {
		return
	}
	decidedAt := t.decidedAt
	recordDecisionSpan(ctx, func() time.Time { return decidedAt }, decisionSpan{
		surface: decisionSpanWithTaskArmAndSubscriber, facts: t.facts, feats: t.feats, decision: t.decision, routeRes: &t.routeRes, taskArm: t.taskArm,
		sessionKey: t.sessionKey, embedInput: t.embedInput, routeMs: t.routeMs,
		reqPricing: t.reqPricing, actPricing: t.actPricing, start: t.requestStart,
	})
}
