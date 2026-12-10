package proxy

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/conversation"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/telemetry/spans"
	"weave-os/router/internal/telemetry/turnrecord"
	"weave-os/router/internal/translate"
)

func (s *Service) anthropicRoutingRequest(
	ctx context.Context,
	endpoint router.TranslationEndpoint,
	body []byte,
	headers http.Header,
	ingress string,
) (context.Context, router.Strategy, *translate.RequestEnvelope, router.Request, error) {
	ctx = s.withUsageObserver(ctx, headers)
	log := observability.FromContext(ctx)
	input, err := newRouteInput(endpoint, body)
	if err != nil {
		return ctx, "", nil, router.Request{}, err
	}
	cleanBody, modelVariant1M, err := cleanRouteBody(log, input.body)
	if err != nil {
		return ctx, "", nil, router.Request{}, err
	}

	env, requirements, err := input.parse(cleanBody)
	if err != nil {
		return ctx, "", nil, router.Request{}, fmt.Errorf("parse request: %w", err)
	}

	clientIdentity := routeClientIdentity(ctx, headers, cleanBody)
	ctx = requestcontext.WithClientIdentity(ctx, clientIdentity)
	ctx = requestcontext.WithClientBudget(ctx, resolveClientBudget(clientIdentity, headers, env.Model(), modelVariant1M))

	apiKeyID, _ := ctx.Value(requestcontext.APIKeyIDContextKey{}).(string)
	ctx = withResponsesContinuation(ctx, s.pinStore, apiKeyID, input.previousResponseID)
	ctx, log, _ = bindRequestLogger(ctx, env, apiKeyID, "", ingress)
	if removed := env.StripRouterFeedbackArtifacts(); removed > 0 {
		log.Info("Stripped router-feedback artifacts from route preview", "removed_messages", removed)
	}
	if removed := env.StripRetiredBetaHistory(); removed > 0 {
		log.Info("Stripped retired beta history from route preview", "removed_messages", removed)
	}
	if removed := env.StripRetiredBetaNotices(); removed > 0 {
		log.Info("Stripped retired beta notices from route preview", "removed_messages", removed)
	}
	strategy := router.StrategyFromContext(ctx)
	features := input.routingFeatures(env)
	ctx = requestcontext.WithRequestImageCount(ctx, features.ImageCount)
	if input.titleGeneration && clientIdentity.ClientApp == requestcontext.ClientAppCodex {
		ctx = context.WithValue(ctx, codexTitleGenerationContextKey{}, true)
	}
	promptText := features.PromptText
	if features.OnlyUserMessageTextAuthoritative || features.OnlyUserMessageText != "" {
		promptText = features.OnlyUserMessageText
	}

	enabledProviders := s.enabledProvidersForRequest(ctx, routeSurfaceProvider(input.endpoint), headers)
	if paidFallbackForbidden(ctx) {
		enabledProviders = restrictToFundedProviders(ctx, headers, enabledProviders)
	}
	outputReserve := contextWindowOutputReserve
	if features.MaxTokens > outputReserve {
		outputReserve = features.MaxTokens
	}
	excluded := s.excludeCodexOAuthOnlyModels(ctx, headers, enabledProviders, s.excludedModelsForRequest(ctx))
	excluded, _ = candidates.ExcludeContextOverflowModels(
		env.ContextOverflowTokenEstimate(),
		env.SignatureTokenSavings(),
		outputReserve,
		enabledProviders,
		excluded,
		s.routing.AvailableModels(),
	)
	excluded, _ = candidates.ExcludeGemini3xOnUnsignedHistory(env, excluded, candidates.WithModel(s.routing.AvailableModels(), features.Model))
	excluded, _ = candidates.ExcludeAdvisorOutrankingModels(env, excluded, s.routableUniverse())

	organizationID, _ := ctx.Value(requestcontext.ExternalIDContextKey{}).(string)
	installationID := ""
	if id := requestcontext.InstallationIDFromContext(ctx); id != uuid.Nil {
		installationID = id.String()
	}
	routingPromptText, routingMessages := routingInputForRequest(ctx, env, promptText)
	return ctx, strategy, env, router.Request{
		RequestedModel:               features.Model,
		ClientBudget:                 requestcontext.ClientBudgetFrom(ctx),
		EstimatedInputTokens:         features.Tokens,
		HasTools:                     features.HasTools,
		HasImages:                    features.HasImages,
		ImageCount:                   features.ImageCount,
		TranslationRequirements:      requirements,
		ReasoningConfigurationSHA256: env.ReasoningConfigurationSHA256(),
		ToolConfigurationSHA256:      env.ToolConfigurationSHA256(),
		PromptText:                   routingPromptText,
		ConversationMessages:         routingMessages,
		AvailableTools:               availableToolsForRouting(env),
		Tools:                        toolsForRouting(env),
		OrganizationID:               organizationID,
		InstallationID:               installationID,
		ClientSessionID:              clientSessionIDForRequest(ctx, env),
		EnabledProviders:             enabledProviders,
		CustomBindings:               s.customBindingsForRequest(ctx),
		PreferredProvider:            preferredProviderForRequest(ctx),
		GatewayProviders:             s.gatewayProvidersForRequest(ctx),
		Candidates:                   router.Candidates{ExcludedModels: excluded, AllowedModels: allowedModelsForRequest(ctx)},
		PreferredModels:              preferredModelsForRequest(ctx),
		RoutingKnobs:                 routingKnobsForRequest(ctx),
	}, nil
}

func cleanRouteBody(log *slog.Logger, body []byte) ([]byte, bool, error) {
	cleanBody, err := stripRoutingMarkerFromMessages(body)
	if err != nil {
		return nil, false, fmt.Errorf("strip routing marker: %w", err)
	}
	if withoutFooter, footerErr := translate.StripFeedbackFooterFromMessages(cleanBody); footerErr != nil {
		log.Error("Failed to strip feedback footer from route preview", "err", footerErr)
	} else {
		cleanBody = withoutFooter
	}
	canonical, hadVariant, modelErr := translate.CanonicalizeModelInBody(cleanBody)
	if modelErr != nil {
		log.Error("Failed to canonicalize model for route preview", "err", modelErr)
		return cleanBody, false, nil
	}
	return canonical, hadVariant, nil
}

func (s *Service) PreviewAnthropicRoute(ctx context.Context, body []byte, headers http.Header) (policy.PreviewResult, error) {
	ctx, strategy, _, req, err := s.anthropicRoutingRequest(ctx, router.EndpointAnthropicMessages, body, headers, "anthropic_route_preview")
	if err != nil {
		return policy.PreviewResult{}, err
	}
	req, err = s.applyTranslationPlan(ctx, req)
	if err != nil {
		return policy.PreviewResult{}, err
	}
	req = s.withPolicyRequestContext(ctx, req)
	registered, ok := s.strategies[strategy]
	if !ok || registered.router == nil {
		return policy.PreviewResult{}, fmt.Errorf("strategy %q requested but no router configured: %w", strategy, router.StrategyUnavailableError(strategy))
	}
	previewer, ok := registered.router.(policy.RoutePreviewer)
	if !ok {
		return policy.PreviewResult{}, fmt.Errorf("strategy %q has no route preview contract: %w", strategy, registered.unavailable)
	}
	return previewer.PreviewRoute(ctx, req)
}

func (s *Service) Route(ctx context.Context, req router.Request) (router.Decision, error) {
	return routeWithSpan(ctx, s, router.StrategyFromContext(ctx), req)
}

func routeWithSpan(ctx context.Context, s *Service, strategy router.Strategy, req router.Request) (router.Decision, error) {
	routeCtx, span := spans.StartRoutingSpan(ctx, strategy, req)
	decision, err := s.routeFor(routeCtx, strategy, req)
	spans.FinishRoutingSpan(span, decision, err)
	return decision, err
}

func (s *Service) RouteAnthropicRequest(ctx context.Context, body []byte, headers http.Header) (router.RouteResult, error) {
	return routeTurnDecision(ctx, s, router.EndpointAnthropicMessages, body, headers)
}

func routeTurnDecision(ctx context.Context, s *Service, endpoint router.TranslationEndpoint, body []byte, headers http.Header) (_ router.RouteResult, err error) {
	var decision router.Decision
	compact := flags.RouteDecisionFormatFrom(ctx) == flags.RouteDecisionFormatCompact
	var routeModels []string
	if compact {
		if ctx, routeModels, err = withRouteDecisionModels(ctx, s.routableUniverse()); err != nil {
			return router.RouteResult{Decision: decision}, err
		}
	}
	if observability.RequestIDFromContext(ctx) == "" {
		ctx = observability.WithRequestID(ctx, uuid.NewString())
	}
	requestStart := s.clock.Now()
	ctx, strategy, env, req, err := s.anthropicRoutingRequest(ctx, endpoint, body, headers, routeIngressNames[endpoint])
	if err != nil {
		return router.RouteResult{Decision: decision}, err
	}
	if !compact {
		decision, err = routeWithSpan(ctx, s, strategy, req)
		if err != nil {
			return router.RouteResult{Decision: decision}, err
		}
		caps := router.Lookup(decision.Model)
		decision.Effort = messagesWireEffort(caps, s.resolveEffort(ctx, decision, caps, false).Sent)
		return router.RouteResult{Decision: decision}, nil
	}
	ctx = telemetry.WithRecorder(ctx, s.newTelemetryRecorder())
	facts := credentials.RequestFactsFrom(ctx, headers)
	turn := turnRequest{Strategy: strategy, APIKeyID: facts.APIKeyID, InstallationID: facts.InstallationID}
	if ctx, req.ForceModel, err = (routeChatCommands{s: s, surface: routeSurfaceProvider(endpoint)}).apply(ctx, env, headers, strategy, facts.APIKeyID, turn.InstallationID, routeModels); err != nil {
		return router.RouteResult{}, err
	}
	feats := env.RoutingFeatures()
	feats.TitleGenHint, _ = ctx.Value(codexTitleGenerationContextKey{}).(bool)
	_, embedInput := conversation.TurnPromptText(feats)
	req.DecisionOnly = true
	req.Candidates.AllowedModels = candidates.IntersectAllowed(req.Candidates.AllowedModels, candidates.ModelSet(routeModels))
	routeStart := s.clock.Now()
	routeCtx, span := spans.StartRoutingSpan(ctx, strategy, req)
	res, err := s.runTurnLoop(routeCtx, env, feats, turn, "", headers, req)
	defer res.ReleaseCooldownProbes()
	spans.FinishRoutingSpan(span, res.Decision, err)
	if err != nil {
		return router.RouteResult{}, err
	}
	routeMs := s.clock.Now().Sub(routeStart).Milliseconds()
	logPlannerOutcome(routeCtx, s.strategyPorts, res)
	decision = res.Decision
	caps := router.Lookup(decision.Model)
	effortResolved := s.resolveEffort(routeCtx, decision, caps, false)
	decision.Effort = messagesWireEffort(caps, routeDecisionEffort(endpoint, body, caps, effortResolved.Sent))
	baselineModel := s.baselineFor(routeCtx, feats.Model)
	reqPricing, _ := catalog.PrimaryPriceFor(baselineModel)
	actPricing, _ := catalog.PrimaryPriceFor(decision.Model)
	recordDecisionSpan(routeCtx, s.clock, decisionSpan{
		surface: decisionSpanWithTaskArmAndSubscriber, facts: facts, feats: feats, decision: decision, routeRes: &res,
		sessionKey: res.SessionKey, embedInput: embedInput, routeMs: routeMs,
		reqPricing: reqPricing, actPricing: actPricing, start: requestStart,
	})
	rec, recorded := recordDecisionHistory(routeCtx, s.strategyPorts, s.pinStore, s.clock.Now, res, decision)
	tokens := s.lifecycle.RouteUsageTokens(s.clock.Now)
	usageDecision, issuesToken := routeUsageDecision(routeCtx, s.pinStore, s.clock.Now, res, decision, rec, recorded)
	if !issuesToken || !tokens.Enabled() {
		return router.RouteResult{Decision: decision, DecisionModels: routeModels}, nil
	}
	telemetryPayload, marshalErr := turnrecord.MarshalRouteUsageTelemetry(routeUsageTelemetryFor(routeCtx, facts, feats, baselineModel, res, effortResolved, routeMs))
	if marshalErr != nil {
		observability.FromContext(routeCtx).Warn("Failed to marshal route usage telemetry", "err", marshalErr)
	}
	usageDecision.Telemetry = telemetryPayload
	usageDecision.ResponseScope = responseLinkScope(routeCtx, facts.APIKeyID)
	return router.RouteResult{Decision: decision, UsageToken: issueRouteUsageToken(routeCtx, tokens, s.pinStore, usageDecision), DecisionModels: routeModels}, nil
}

func routeUsageTelemetryFor(
	ctx context.Context,
	facts requestcontext.RequestFacts,
	feats translate.RoutingFeatures,
	baselineModel string,
	res routingpolicy.TurnRoute,
	effort dispatch.EffortResolution,
	routeMs int64,
) turnrecord.RouteUsageTelemetry {
	decision := res.Decision
	usageTelemetry := turnrecord.RouteUsageTelemetry{
		RequestID:            facts.RequestID,
		RequestedModel:       feats.Model,
		BaselineModel:        baselineModel,
		DecisionReason:       telemetryDecisionReason(ctx, decision.Reason),
		APIKeyID:             facts.APIKeyID,
		RouterUserID:         auth.UserIDFrom(ctx),
		ClientSessionID:      facts.Client.SessionID,
		DeviceID:             facts.Client.DeviceID,
		ClientApp:            facts.Client.TelemetryClientApp(),
		TurnType:             string(res.TurnType),
		StickyHit:            res.StickyHit,
		PinTier:              res.PinTier,
		PinAgeSec:            res.PinAgeSec,
		EstimatedInputTokens: feats.Tokens,
		RouteLatencyMs:       routeMs,
		FreshDecisionModel:   res.Fresh.Model,
		EffortSelected:       effort.Selected,
		EffortSent:           effort.Sent,
		EffortSource:         effort.Source,
		PriorPromptTokens:    res.PriorPromptTokens,
		PrefixTrimmed:        res.PrefixTrimmed,
	}
	if !res.PriorServedEndedAt.IsZero() {
		usageTelemetry.PriorServedEndedAtMicros = res.PriorServedEndedAt.UnixMicro()
	}
	if decision.Metadata != nil {
		usageTelemetry.RouteID = decision.Metadata.RouteID
	}
	if pinReq, requested := router.PolicyPinRequestFrom(ctx); requested {
		honoured := pinReq.Authorized && decision.Metadata != nil && decision.Metadata.PolicyPinHonoured
		usageTelemetry.PolicyPinRequested = &requested
		usageTelemetry.PolicyPinHonoured = &honoured
	}
	if res.PlannerDecision.Evaluated() {
		savings := res.PlannerDecision.ExpectedSavingsUSD
		eviction := res.PlannerDecision.EvictionCostUSD
		cold := res.PlannerDecision.PinCacheCold
		usageTelemetry.PlannerOutcome = plannerOutcomeAttr(res)
		usageTelemetry.PlannerReason = res.PlannerDecision.Reason
		usageTelemetry.PlannerPinModel = res.PinModel
		usageTelemetry.PlannerPinProvider = res.PinProvider
		usageTelemetry.PlannerExpectedSavingsUSD = &savings
		usageTelemetry.PlannerEvictionCostUSD = &eviction
		usageTelemetry.PlannerPinCacheCold = &cold
	}
	return usageTelemetry
}

func messagesWireEffort(caps router.ModelSpec, sent string) string {
	if caps.Supports(router.CapExtendedThinking) && !caps.Supports(router.CapAdaptiveThinking) {
		return ""
	}
	return sent
}

func routeClientIdentity(ctx context.Context, headers http.Header, body []byte) requestcontext.ClientIdentity {
	clientIdentity := requestcontext.ClientIdentityFrom(ctx)
	headerIdentity := requestcontext.ClientIdentityFromHeaders(headers)
	if clientIdentity.ClientApp == "" {
		clientIdentity.ClientApp = headerIdentity.ClientApp
	}
	if clientIdentity.UserAgent == "" {
		clientIdentity.UserAgent = headerIdentity.UserAgent
	}
	if clientIdentity.SessionID == "" {
		clientIdentity.SessionID = requestcontext.AnthropicClientSessionID(headers, requestcontext.ParseClaudeCodeMetadata(gjson.GetBytes(body, "metadata.user_id").String()))
	}
	return clientIdentity
}
