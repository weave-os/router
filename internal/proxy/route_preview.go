package proxy

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/telemetry/spans"
	"weave-os/router/internal/translate"
)

func (s *Service) anthropicRoutingRequest(
	ctx context.Context,
	body []byte,
	headers http.Header,
	ingress string,
) (context.Context, router.Strategy, *translate.RequestEnvelope, router.Request, error) {
	ctx = s.withUsageObserver(ctx, headers)
	log := observability.FromContext(ctx)
	cleanBody, err := stripRoutingMarkerFromMessages(body)
	if err != nil {
		return ctx, "", nil, router.Request{}, fmt.Errorf("strip routing marker: %w", err)
	}
	if withoutFooter, footerErr := translate.StripFeedbackFooterFromMessages(cleanBody); footerErr != nil {
		log.Error("Failed to strip feedback footer from route preview", "err", footerErr)
	} else {
		cleanBody = withoutFooter
	}
	var modelVariant1M bool
	if canonical, hadVariant, modelErr := translate.CanonicalizeModelInBody(cleanBody); modelErr != nil {
		log.Error("Failed to canonicalize model for route preview", "err", modelErr)
	} else {
		cleanBody = canonical
		modelVariant1M = hadVariant
	}

	env, err := translate.ParseAnthropic(cleanBody)
	if err != nil {
		return ctx, "", nil, router.Request{}, fmt.Errorf("parse request: %w", err)
	}

	clientIdentity := routeClientIdentity(ctx, headers, cleanBody)
	ctx = requestcontext.WithClientIdentity(ctx, clientIdentity)
	ctx = requestcontext.WithClientBudget(ctx, resolveClientBudget(clientIdentity, headers, env.Model(), modelVariant1M))

	apiKeyID, _ := ctx.Value(requestcontext.APIKeyIDContextKey{}).(string)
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
	features := env.RoutingFeatures()
	ctx = requestcontext.WithRequestImageCount(ctx, features.ImageCount)
	promptText := features.PromptText
	if features.OnlyUserMessageText != "" {
		promptText = features.OnlyUserMessageText
	}

	enabledProviders := s.enabledProvidersForRequest(ctx, providers.ProviderAnthropic, headers)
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
		TranslationRequirements:      env.TranslationRequirements(router.EndpointAnthropicMessages),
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
		GatewayProviders:             s.gatewayProvidersForRequest(ctx),
		Candidates:                   router.Candidates{ExcludedModels: excluded, AllowedModels: allowedModelsForRequest(ctx)},
		PreferredModels:              preferredModelsForRequest(ctx),
		RoutingKnobs:                 routingKnobsForRequest(ctx),
	}, nil
}

func (s *Service) PreviewAnthropicRoute(ctx context.Context, body []byte, headers http.Header) (policy.PreviewResult, error) {
	ctx, strategy, _, req, err := s.anthropicRoutingRequest(ctx, body, headers, "anthropic_route_preview")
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

func (s *Service) RouteAnthropicRequest(ctx context.Context, body []byte, headers http.Header) (_ router.RouteResult, err error) {
	var decision router.Decision
	compact := flags.RouteDecisionFormatFrom(ctx) == flags.RouteDecisionFormatCompact
	var routeModels []string
	if compact {
		if ctx, routeModels, err = withRouteDecisionModels(ctx); err != nil {
			return router.RouteResult{Decision: decision}, err
		}
	}
	ctx, strategy, env, req, err := s.anthropicRoutingRequest(ctx, body, headers, "anthropic_route")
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
	apiKeyID, _ := ctx.Value(requestcontext.APIKeyIDContextKey{}).(string)
	turn := turnRequest{Strategy: strategy, APIKeyID: apiKeyID, InstallationID: requestcontext.InstallationIDFromContext(ctx)}
	if ctx, req.ForceModel, err = (routeChatCommands{s}).apply(ctx, env, headers, strategy, apiKeyID, turn.InstallationID, routeModels); err != nil {
		return router.RouteResult{}, err
	}
	req.DecisionOnly = true
	req.Candidates.AllowedModels = candidates.IntersectAllowed(req.Candidates.AllowedModels, candidates.ModelSet(routeModels))
	routeCtx, span := spans.StartRoutingSpan(ctx, strategy, req)
	res, err := s.runTurnLoop(routeCtx, env, env.RoutingFeatures(), turn, "", headers, req)
	defer res.ReleaseCooldownProbes()
	spans.FinishRoutingSpan(span, res.Decision, err)
	if err != nil {
		return router.RouteResult{}, err
	}
	decision = res.Decision
	caps := router.Lookup(decision.Model)
	decision.Effort = messagesWireEffort(caps, routeDecisionEffort(body, caps, s.resolveEffort(routeCtx, decision, caps, false).Sent))
	if rec, recorded := recordDecisionHistory(routeCtx, s.strategyPorts, s.pinStore, s.clock.Now, res, decision); recorded {
		return router.RouteResult{Decision: decision, UsageToken: mintRouteUsageToken(routeCtx, s.lifecycle.RouteUsageTokens(s.clock.Now), routingpolicy.StrategyForTurnRoute(res), rec)}, nil
	}
	return router.RouteResult{Decision: decision}, nil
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
