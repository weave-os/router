package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/conversation"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/armid"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/telemetry/turnrecord"
)

func mintRouteUsageToken(ctx context.Context, tokens conversation.RouteUsageTokens, strategy router.Strategy, rec continuity.TurnHistoryRecord, telemetryPayload json.RawMessage) string {
	token, err := tokens.Mint(conversation.RouteUsageClaims{
		InstallationID: rec.InstallationID, SessionKey: rec.SessionKey, PinRole: rec.PinRole, Strategy: strategy,
		ServedModel: rec.Usage.ServedModel, ServedProvider: rec.Usage.ServedProvider, DecidedAtMicros: rec.Usage.EndedAt.UnixMicro(),
		PriorServedModel: rec.Usage.PriorServedModel, SessionEverSwitched: rec.Usage.SessionEverSwitched,
		MessageCount: rec.Usage.MessageCount, CacheWriteTTL: rec.Usage.CacheWriteTTL,
		Telemetry: telemetryPayload,
	})
	if err != nil && !errors.Is(err, conversation.ErrHandoffUnavailable) {
		observability.FromContext(ctx).Warn("Failed to mint route usage token", "err", err)
	}
	return token
}

type RouteUsageRecorder struct{ s *Service }

func NewRouteUsageRecorder(svc *Service) RouteUsageRecorder { return RouteUsageRecorder{s: svc} }

func (r RouteUsageRecorder) RecordRouteUsage(ctx context.Context, token string, report router.RouteUsageReport) (bool, error) {
	s := r.s
	claims, err := s.lifecycle.RouteUsageTokens(s.clock.Now).Parse(token, requestcontext.InstallationIDFromContext(ctx))
	if err != nil {
		return false, err
	}
	if s.pinStore == nil || s.strategyPorts.History == nil {
		return false, nil
	}
	if gateway, ok := requestcontext.UpstreamGatewayFrom(ctx); ok && gateway.SessionID == "" {
		ctx = requestcontext.WithUpstreamGateway(ctx, requestcontext.UpstreamGatewaySession{Asserted: sessionKeyHex(claims.SessionKey)}, nil)
	}
	usage := sessionpin.Usage{
		ServedModel: routeUsageServedModel(ctx, claims, report.Model), ServedProvider: claims.ServedProvider,
		InputTokens: routeUsageInputTokens(claims.ServedProvider, report), CachedReadTokens: report.CacheReadInputTokens, CachedWriteTokens: report.CacheCreationInputTokens, OutputTokens: report.OutputTokens,
		OutputLimitReached: report.OutputLimitReached,
		PriorServedModel:   claims.PriorServedModel, SessionEverSwitched: claims.SessionEverSwitched,
		MessageCount: claims.MessageCount, CacheWriteTTL: claims.CacheWriteTTL,
	}
	usage.PromptTokens = servedPromptTokens(usage.ServedProvider, usage.InputTokens, usage.CachedReadTokens, usage.CachedWriteTokens)
	rows := routingpolicy.NewSessionPins(s.pinStore, s.clock.Now, claims.Strategy).HistoryRows()
	applied, err := s.strategyPorts.History.RecordRouteUsage(routingpolicy.StrategyContext(ctx, claims.Strategy), rows, continuity.RouteUsageRecord{
		SessionKey: claims.SessionKey, PinRole: claims.PinRole, DecidedModel: claims.ServedModel, DecidedAt: time.UnixMicro(claims.DecidedAtMicros), Usage: usage,
	})
	if err != nil {
		return applied, err
	}
	if params, ok := turnrecord.BuildRouteUsageParams(turnrecord.RouteUsageParamsInput{
		InstallationID:   claims.InstallationID,
		SessionKey:       claims.SessionKey[:],
		PinRole:          claims.PinRole,
		Strategy:         string(claims.Strategy),
		ServedProvider:   claims.ServedProvider,
		PriorServedModel: claims.PriorServedModel,
		DecidedAt:        time.UnixMicro(claims.DecidedAtMicros),
		Now:              s.clock.Now(),
		FallbackReqID:    observability.RequestIDFromContext(ctx),
		FallbackAPIKeyID: requestcontext.APIKeyIDFromContext(ctx),
		FallbackUserID:   auth.UserIDFrom(ctx),
		TelemetryPayload: claims.Telemetry,
		Usage:            usage,
		Report:           report,
	}); ok {
		s.fireTelemetry(ctx, params)
	}
	return applied, nil
}

func routeUsageServedModel(ctx context.Context, claims conversation.RouteUsageClaims, reported string) string {
	decided, _ := armid.SplitEffort(claims.ServedModel)
	aliases := requestcontext.RouteDecisionModelAliasesFromContext(ctx)
	model := router.StripDateSuffix(returnedModelNameResolver(aliases, credentials.GatewayModelAliasMaps(credentials.ExternalKeysFromContext(ctx)))(strings.TrimSpace(reported)))
	fallbacks := router.RouteDecisionModelsAllowedBy(router.RouteDecisionModelsFor(aliases, flags.RouteDecisionModelsFrom(ctx)), allowedModelsForRequest(ctx))
	if model == decided || !slices.Contains(fallbacks, model) {
		return claims.ServedModel
	}
	return model
}

func routeUsageInputTokens(provider string, report router.RouteUsageReport) int {
	if providers.FamilyFor(provider) == providers.FamilyAnthropic {
		return report.InputTokens
	}
	return min(report.InputTokens+report.CacheReadInputTokens+report.CacheCreationInputTokens, math.MaxInt32)
}
