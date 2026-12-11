package proxy

import (
	"context"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"time"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/routingpolicy"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/telemetry/spans"
)

type routeTurnRequest struct {
	Request        router.Request
	Header         http.Header
	ResponseHeader http.Header
	CheckTarget    func(provider string) error
	Started        time.Time
	Failure        routeFailureRequest
	FailureMessage string
	IsUserPrompt   bool
}

func routeTurn(ctx context.Context, s *Service, clock auth.Clock, log *slog.Logger, turn routeTurnRequest, route func(routeCtx context.Context) (routingpolicy.TurnRoute, error)) (routingpolicy.TurnRoute, int64, error) {
	routeCtx, routeSpan := spans.StartRoutingSpan(ctx, turn.Failure.Strategy, turn.Request)
	routeRes, err := route(routeCtx)
	if err == nil {
		preferCustomerKeyProvider(ctx, log, turn.Header, turn.Request.PlanProviders, &routeRes, turn.CheckTarget)
	}
	spans.FinishRoutingSpan(routeSpan, routeRes.Decision, err)
	routeMs := clock.Now().Sub(turn.Started).Milliseconds()
	if err != nil {
		level := slog.LevelError
		if policy.IsRequestLimitRejection(err) {
			level = slog.LevelWarn
		}
		log.Log(ctx, level, turn.FailureMessage, "err", err, "route_ms", routeMs, "requested_model", turn.Request.RequestedModel, "total_input_tokens", turn.Request.EstimatedInputTokens)
		s.recordPolicyPinRouteFailure(ctx, turn.Failure, routeRes.TurnType, turn.IsUserPrompt, err)
		return routeRes, routeMs, err
	}
	if routeRes.ClassifierSkippedForcePin() {
		turn.ResponseHeader.Set(requestcontext.HeaderRouterForceModelSkipped, "classifier")
	}
	return routeRes, routeMs, nil
}

func withRouteSessionState(ctx context.Context, routeRes routingpolicy.TurnRoute) context.Context {
	if len(routeRes.SessionDisabledProviders) > 0 {
		ctx = context.WithValue(ctx, SessionDisabledProvidersContextKey{}, routeRes.SessionDisabledProviders)
	}
	if len(routeRes.ObservedOverflowModels) > 0 {
		ctx = context.WithValue(ctx, ObservedOverflowModelsContextKey{}, routeRes.ObservedOverflowModels)
	}
	if len(routeRes.SessionDemotedModels) > 0 {
		ctx = context.WithValue(ctx, SessionDemotedModelsContextKey{}, routeRes.SessionDemotedModels)
		if len(routeRes.SessionCooldownModels) > 0 {
			ctx = context.WithValue(ctx, SessionCooldownModelsContextKey{}, routeRes.SessionCooldownModels)
		}
		if len(routeRes.SessionStrikeReadmitModels) > 0 {
			ctx = context.WithValue(ctx, SessionStrikeReadmitModelsContextKey{}, routeRes.SessionStrikeReadmitModels)
		}
	}
	if len(routeRes.CooldownProbeDeniedModels) > 0 {
		ctx = context.WithValue(ctx, SessionCooldownProbeDeniedModelsContextKey{}, routeRes.CooldownProbeDeniedModels)
	}
	return ctx
}

func preferCustomerKeyProvider(ctx context.Context, log *slog.Logger, headers http.Header, planProviders map[string]struct{}, routeRes *routingpolicy.TurnRoute, checkTarget func(provider string) error) {
	decision := &routeRes.Decision
	if !customerKeyPreferenceAllowed(*routeRes) {
		return
	}
	enabled := candidates.WithoutProviders(routeRes.TranslationEnabledProviders, routeRes.SessionDisabledProviders)
	if checkTarget != nil {
		maps.DeleteFunc(enabled, func(provider string, _ struct{}) bool { return checkTarget(provider) != nil })
	}
	provider, ok := credentials.CustomerKeyProvider(ctx, headers, decision.Model, decision.Provider, enabled, catalog.PreferredProviderFor(decision.Model, preferredProviderForRequest(ctx), planProviders))
	if !ok {
		return
	}
	log.Info("Routing model to customer BYOK provider", "model", decision.Model, "routed_provider", decision.Provider, "provider", provider)
	decision.Provider = provider
}

func customerKeyPreferenceAllowed(routeRes routingpolicy.TurnRoute) bool {
	decision := routeRes.Decision
	policyPinned := decision.Metadata != nil && decision.Metadata.PolicyPinHonoured
	return routeRes.TranslationEnabledProviders != nil && !routeRes.HardPinned && !routeRes.UserForced && routeRes.OverloadProbe == nil &&
		!policyPinned && !routingpolicy.IsUserForcedReason(decision.Reason)
}

func geminiTargetCheck(s *Service, req router.Request) func(provider string) error {
	if req.TranslationRequirements.GeminiCandidateCountRequiresNative {
		return func(provider string) error {
			if s.ingress.Gemini.CheckTarget(provider) != nil {
				return ErrTranslationCompatibleProviderUnavailable
			}
			return nil
		}
	}
	if req.TranslationRequirements.CrossFormatEmit {
		return nil
	}
	return s.ingress.Gemini.CheckTarget
}

func resolveGeminiDispatchBindings(ctx context.Context, s *Service, req router.Request, decision router.Decision) ([]catalog.ProviderBinding, error) {
	checkTarget := geminiTargetCheck(s, req)
	if checkTarget != nil {
		if err := checkTarget(decision.Provider); err != nil {
			return nil, err
		}
	}
	bindings := bindingsTheSurfaceAccepts(s.resolveBindingsForDispatch(ctx, decision), checkTarget)
	if req.TranslationRequirements.GeminiCandidateCountRequiresNative && len(bindings) == 0 {
		return nil, ErrTranslationCompatibleProviderUnavailable
	}
	return bindings, nil
}

func bindingsTheSurfaceAccepts(bindings []catalog.ProviderBinding, checkTarget func(provider string) error) []catalog.ProviderBinding {
	if checkTarget == nil {
		return bindings
	}
	return slices.DeleteFunc(slices.Clone(bindings), func(b catalog.ProviderBinding) bool { return checkTarget(b.Provider) != nil })
}
