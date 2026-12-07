package proxy

import (
	"context"
	"log/slog"
	"net/http"
	"time"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/routingpolicy"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/telemetry/spans"
)

type routeTurnRequest struct {
	Request        router.Request
	Header         http.Header
	Started        time.Time
	Failure        routeFailureRequest
	FailureMessage string
	IsUserPrompt   bool
}

func routeTurn(ctx context.Context, s *Service, clock auth.Clock, log *slog.Logger, turn routeTurnRequest, route func(routeCtx context.Context) (routingpolicy.TurnRoute, error)) (routingpolicy.TurnRoute, int64, error) {
	routeCtx, routeSpan := spans.StartRoutingSpan(ctx, turn.Failure.Strategy, turn.Request)
	routeRes, err := route(routeCtx)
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
	preferCustomerKeyProvider(ctx, log, turn.Header, &routeRes)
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

func preferCustomerKeyProvider(ctx context.Context, log *slog.Logger, headers http.Header, routeRes *routingpolicy.TurnRoute) {
	decision := &routeRes.Decision
	if !customerKeyPreferenceAllowed(*routeRes) {
		return
	}
	enabled := candidates.WithoutProviders(routeRes.TranslationEnabledProviders, routeRes.SessionDisabledProviders)
	contextTokens := routeRes.ContextEstimate + contextWindowOutputReserve
	provider, ok := credentials.CustomerKeyProvider(ctx, headers, decision.Model, decision.Provider, enabled, contextTokens)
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
