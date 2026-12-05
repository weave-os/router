package proxy

import (
	"cmp"
	"context"
	"errors"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/conversation"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/armid"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/telemetry/turnrecord"
)

func mintRouteUsageToken(ctx context.Context, tokens conversation.RouteUsageTokens, strategy router.Strategy, rec continuity.TurnHistoryRecord, tel conversation.RouteUsageTelemetry) string {
	token, err := tokens.Mint(conversation.RouteUsageClaims{
		InstallationID: rec.InstallationID, SessionKey: rec.SessionKey, PinRole: rec.PinRole, Strategy: strategy,
		ServedModel: rec.Usage.ServedModel, ServedProvider: rec.Usage.ServedProvider, DecidedAtMicros: rec.Usage.EndedAt.UnixMicro(),
		PriorServedModel: rec.Usage.PriorServedModel, SessionEverSwitched: rec.Usage.SessionEverSwitched,
		MessageCount: rec.Usage.MessageCount, CacheWriteTTL: rec.Usage.CacheWriteTTL,
		Telemetry: tel,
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
	if err != nil || !applied {
		return applied, err
	}
	fireRouteUsageTelemetry(ctx, s, claims, usage, report)
	return true, nil
}

func fireRouteUsageTelemetry(ctx context.Context, s *Service, claims conversation.RouteUsageClaims, usage sessionpin.Usage, report router.RouteUsageReport) {
	if claims.InstallationID == uuid.Nil {
		return
	}
	tel := claims.Telemetry
	decidedAt := time.UnixMicro(claims.DecidedAtMicros)
	servedModel, _ := armid.SplitEffort(usage.ServedModel)
	requestID := cmp.Or(tel.RequestID, observability.RequestIDFromContext(ctx), uuid.New().String())
	baselineModel := cmp.Or(tel.BaselineModel, tel.RequestedModel)
	reqPricing, _ := catalog.PrimaryPriceFor(baselineModel)
	actPricing, _ := catalog.PrimaryPriceFor(servedModel)
	promptTokens := catalog.PromptTokens(usage.InputTokens, usage.CachedWriteTokens, usage.CachedReadTokens, claims.ServedProvider)
	totalLatencyMs := max(s.clock.Now().Sub(decidedAt).Milliseconds(), tel.RouteLatencyMs)
	s.fireTelemetry(ctx, turnrecord.InsertTelemetryParams{
		InstallationID:            claims.InstallationID.String(),
		APIKeyID:                  cmp.Or(tel.APIKeyID, requestcontext.APIKeyIDFromContext(ctx)),
		RequestID:                 requestID,
		SpanType:                  "router.upstream",
		TraceID:                   requestID,
		Timestamp:                 decidedAt,
		RequestedModel:            tel.RequestedModel,
		DecisionModel:             servedModel,
		DecisionProvider:          claims.ServedProvider,
		DecisionReason:            tel.DecisionReason,
		EstimatedInputTokens:      int32(tel.EstimatedInputTokens),
		StickyHit:                 tel.StickyHit,
		PinTier:                   tel.PinTier,
		PinAgeSec:                 int64PtrIf(tel.StickyHit && tel.PinAgeSec > 0, tel.PinAgeSec),
		InputTokens:               int32(usage.InputTokens),
		OutputTokens:              int32(usage.OutputTokens),
		CacheCreationTokens:       cacheTokenPtr(usage.CachedWriteTokens),
		CacheReadTokens:           cacheTokenPtr(usage.CachedReadTokens),
		RequestedInputCostUSD:     catalog.EffectiveInputCost(usage.InputTokens, usage.CachedWriteTokens, usage.CachedReadTokens, reqPricing, claims.ServedProvider, catalog.UsageModifiers{}),
		RequestedOutputCostUSD:    catalog.EffectiveOutputCost(promptTokens, usage.OutputTokens, reqPricing, catalog.UsageModifiers{}),
		ActualInputCostUSD:        catalog.EffectiveInputCost(usage.InputTokens, usage.CachedWriteTokens, usage.CachedReadTokens, actPricing, claims.ServedProvider, catalog.UsageModifiers{}),
		ActualOutputCostUSD:       catalog.EffectiveOutputCost(promptTokens, usage.OutputTokens, actPricing, catalog.UsageModifiers{}),
		RouteLatencyMs:            tel.RouteLatencyMs,
		TotalLatencyMs:            totalLatencyMs,
		UpstreamStatusCode:        http.StatusOK,
		Strategy:                  string(claims.Strategy),
		RouteID:                   tel.RouteID,
		DeviceID:                  tel.DeviceID,
		SessionID:                 tel.ClientSessionID,
		RouterUserID:              cmp.Or(tel.RouterUserID, auth.UserIDFrom(ctx)),
		ClientApp:                 tel.ClientApp,
		TurnType:                  tel.TurnType,
		StopReason:                stringPtrOrEmpty(report.StopReason),
		SessionKey:                claims.SessionKey[:],
		Role:                      claims.PinRole,
		FreshDecisionModel:        tel.FreshDecisionModel,
		EffortSelected:            tel.EffortSelected,
		EffortSent:                tel.EffortSent,
		EffortSource:              tel.EffortSource,
		PlannerOutcome:            tel.PlannerOutcome,
		PlannerReason:             tel.PlannerReason,
		PlannerPinModel:           tel.PlannerPinModel,
		PlannerPinProvider:        tel.PlannerPinProvider,
		PlannerExpectedSavingsUSD: tel.PlannerExpectedSavingsUSD,
		PlannerEvictionCostUSD:    tel.PlannerEvictionCostUSD,
		PlannerPinCacheCold:       tel.PlannerPinCacheCold,
	})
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
