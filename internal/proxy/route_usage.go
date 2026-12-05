package proxy

import (
	"context"
	"errors"
	"math"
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
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/telemetry/turnrecord"
)

const routeDecisionWriteBudget = 250 * time.Millisecond

func routeUsageDecision(ctx context.Context, store sessionpin.Store, now func() time.Time, res routingpolicy.TurnRoute, decision router.Decision, rec continuity.TurnHistoryRecord, recorded bool) (sessionpin.RouteDecision, bool) {
	if recorded {
		return routeDecisionFromHistory(rec, routingpolicy.StrategyForTurnRoute(res), sessionpin.RouteDecisionSwitchHistory), true
	}
	if store == nil || res.HardPinned || res.CallerModelPassthrough || !routingpolicy.IsUserForcedReason(res.Decision.Reason) ||
		res.InstallationID == uuid.Nil || res.SessionKey == ([sessionpin.SessionKeyLen]byte{}) || !sessionpin.Enabled(ctx) {
		return sessionpin.RouteDecision{}, false
	}
	forced := switchHistoryRecord(res, sessionpin.Usage{ServedModel: decision.ServedIdentity(), ServedProvider: decision.Provider, EndedAt: now()})
	d := routeDecisionFromHistory(forced, routingpolicy.StrategyForTurnRoute(res), sessionpin.RouteDecisionForceHistory)
	if prior := routingpolicy.NewForceModelPins(store, now).LoadHistory(ctx, res.SessionKey, res.PinRole); !prior.LastTurnEndedAt.IsZero() {
		d.ReplacesTurnEndedAt, d.ReplacesServedModel = prior.LastTurnEndedAt, prior.LastServedModel
	}
	return d, true
}

func routeDecisionFromHistory(rec continuity.TurnHistoryRecord, strategy router.Strategy, target sessionpin.RouteDecisionTarget) sessionpin.RouteDecision {
	return sessionpin.RouteDecision{
		InstallationID: rec.InstallationID, SessionKey: rec.SessionKey, PinRole: rec.PinRole, Target: target, Strategy: strategy,
		DecidedModel: rec.Usage.ServedModel, DecidedProvider: rec.Usage.ServedProvider, DecidedAt: rec.Usage.EndedAt.Truncate(time.Microsecond),
		PriorServedModel: rec.Usage.PriorServedModel, SessionEverSwitched: rec.Usage.SessionEverSwitched,
		MessageCount: rec.Usage.MessageCount, CacheWriteTTL: rec.Usage.CacheWriteTTL,
	}
}

func issueRouteUsageToken(ctx context.Context, tokens conversation.RouteUsageTokens, store sessionpin.Store, d sessionpin.RouteDecision) string {
	decisions, ok := store.(sessionpin.RouteDecisionStore)
	if !ok || !tokens.Enabled() {
		return ""
	}
	d.RouteID = uuid.New()
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), routeDecisionWriteBudget)
	defer cancel()
	log := observability.FromContext(ctx)
	if err := decisions.InsertRouteDecision(writeCtx, d, conversation.RouteUsageTokenTTL); err != nil {
		log.Warn("Route decision write failed; returning the decision without a route token", "event", "route_decision_write_failed", "err", err)
		return ""
	}
	token, err := tokens.Mint(d.RouteID)
	if err != nil {
		log.Warn("Failed to mint route usage token", "err", err)
	}
	return token
}

type RouteUsageRecorder struct{ s *Service }

func NewRouteUsageRecorder(svc *Service) RouteUsageRecorder { return RouteUsageRecorder{s: svc} }

func (r RouteUsageRecorder) RecordRouteUsage(ctx context.Context, token string, report router.RouteUsageReport) (bool, error) {
	s := r.s
	tokens := s.lifecycle.RouteUsageTokens(s.clock.Now)
	installationID := requestcontext.InstallationIDFromContext(ctx)
	routeID, err := tokens.ParseRouteID(token)
	if err != nil {
		return r.recordLegacyRouteUsage(ctx, tokens, token, installationID, report)
	}
	if installationID == uuid.Nil {
		return false, router.ErrRouteUsageTokenInvalid
	}
	decisions, ok := s.pinStore.(sessionpin.RouteDecisionStore)
	if !ok {
		return false, nil
	}
	d, found, err := decisions.ConsumeRouteDecision(ctx, routeID, installationID)
	switch {
	case errors.Is(err, sessionpin.ErrRouteDecisionInstallationMismatch):
		return false, router.ErrRouteUsageTokenInvalid
	case err != nil:
		return false, err
	case !found:
		return false, nil
	}
	applied, err := r.applyRouteUsage(ctx, d, report, routeUsageCaller{})
	if err != nil {
		if releaseErr := decisions.ReleaseRouteDecision(context.WithoutCancel(ctx), routeID, installationID); releaseErr != nil {
			observability.FromContext(ctx).Warn("Failed to release route decision after a usage write error", "err", releaseErr)
		}
	}
	return applied, err
}

func (r RouteUsageRecorder) recordLegacyRouteUsage(ctx context.Context, tokens conversation.RouteUsageTokens, token string, installationID uuid.UUID, report router.RouteUsageReport) (bool, error) {
	claims, err := tokens.ParseLegacy(token, installationID)
	if err != nil {
		return false, err
	}
	return r.applyRouteUsage(ctx, sessionpin.RouteDecision{
		InstallationID: claims.InstallationID, SessionKey: claims.SessionKey, PinRole: claims.PinRole, Target: sessionpin.RouteDecisionSwitchHistory,
		Strategy: claims.Strategy, DecidedModel: claims.ServedModel, DecidedProvider: claims.ServedProvider, DecidedAt: time.UnixMicro(claims.DecidedAtMicros),
		PriorServedModel: claims.PriorServedModel, SessionEverSwitched: claims.SessionEverSwitched,
		MessageCount: claims.MessageCount, CacheWriteTTL: claims.CacheWriteTTL, Telemetry: claims.Telemetry,
	}, report, routeUsageCaller{apiKeyID: requestcontext.APIKeyIDFromContext(ctx), userID: auth.UserIDFrom(ctx)})
}

type routeUsageCaller struct{ apiKeyID, userID string }

func (r RouteUsageRecorder) applyRouteUsage(ctx context.Context, d sessionpin.RouteDecision, report router.RouteUsageReport, caller routeUsageCaller) (bool, error) {
	s := r.s
	if s.pinStore == nil || (d.Target == sessionpin.RouteDecisionSwitchHistory && s.strategyPorts.History == nil) {
		return false, nil
	}
	if gateway, ok := requestcontext.UpstreamGatewayFrom(ctx); ok && gateway.SessionID == "" {
		ctx = requestcontext.WithUpstreamGateway(ctx, requestcontext.UpstreamGatewaySession{Asserted: sessionKeyHex(d.SessionKey)}, nil)
	}
	usage := sessionpin.Usage{
		ServedModel: routeUsageServedModel(ctx, d.DecidedModel, report.Model), ServedProvider: d.DecidedProvider,
		InputTokens: routeUsageInputTokens(d.DecidedProvider, report), CachedReadTokens: report.CacheReadInputTokens, CachedWriteTokens: report.CacheCreationInputTokens, OutputTokens: report.OutputTokens,
		OutputLimitReached: report.OutputLimitReached,
		PriorServedModel:   d.PriorServedModel, SessionEverSwitched: d.SessionEverSwitched,
		MessageCount: d.MessageCount, CacheWriteTTL: d.CacheWriteTTL,
	}
	usage.PromptTokens = servedPromptTokens(usage.ServedProvider, usage.InputTokens, usage.CachedReadTokens, usage.CachedWriteTokens)
	var applied bool
	var err error
	if d.Target == sessionpin.RouteDecisionForceHistory {
		applied, err = recordForcedRouteUsage(ctx, s.pinStore, s.clock.Now(), d, usage)
	} else {
		rows := routingpolicy.NewSessionPins(s.pinStore, s.clock.Now, d.Strategy).HistoryRows()
		applied, err = s.strategyPorts.History.RecordRouteUsage(routingpolicy.StrategyContext(ctx, d.Strategy), rows, continuity.RouteUsageRecord{
			SessionKey: d.SessionKey, PinRole: d.PinRole, DecidedModel: d.DecidedModel, DecidedAt: d.DecidedAt, Usage: usage,
		})
	}
	if err != nil {
		return applied, err
	}
	if params, ok := turnrecord.BuildRouteUsageParams(turnrecord.RouteUsageParamsInput{
		InstallationID:   d.InstallationID,
		SessionKey:       d.SessionKey[:],
		PinRole:          d.PinRole,
		Strategy:         string(d.Strategy),
		ServedProvider:   d.DecidedProvider,
		PriorServedModel: d.PriorServedModel,
		DecidedAt:        d.DecidedAt,
		Now:              s.clock.Now(),
		FallbackAPIKeyID: caller.apiKeyID,
		FallbackUserID:   caller.userID,
		TelemetryPayload: d.Telemetry,
		Usage:            usage,
		Report:           report,
	}); ok {
		s.fireTelemetry(ctx, params)
	}
	return applied, nil
}

func recordForcedRouteUsage(ctx context.Context, store sessionpin.Store, now time.Time, d sessionpin.RouteDecision, usage sessionpin.Usage) (bool, error) {
	if usage.InputTokens == 0 && usage.OutputTokens == 0 && usage.CachedReadTokens == 0 && usage.CachedWriteTokens == 0 {
		return false, nil
	}
	usage.Strategy = d.Strategy
	usage.EndedAt = now
	usage.ReplacesTurnEndedAt, usage.ReplacesServedModel = d.ReplacesTurnEndedAt, d.ReplacesServedModel
	err := store.UpdateUsage(ctx, d.SessionKey, routingpolicy.ForceModelHistoryRole(d.PinRole), usage)
	if errors.Is(err, sessionpin.ErrUsageSuperseded) {
		return false, nil
	}
	return err == nil, err
}

func routeUsageServedModel(ctx context.Context, decidedModel, reported string) string {
	decided, _ := armid.SplitEffort(decidedModel)
	aliases := requestcontext.RouteDecisionModelAliasesFromContext(ctx)
	model := router.StripDateSuffix(returnedModelNameResolver(aliases, credentials.GatewayModelAliasMaps(credentials.ExternalKeysFromContext(ctx)))(strings.TrimSpace(reported)))
	fallbacks := router.RouteDecisionModelsAllowedBy(router.RouteDecisionModelsFor(aliases, flags.RouteDecisionModelsFrom(ctx)), allowedModelsForRequest(ctx))
	if model == decided || !slices.Contains(fallbacks, model) {
		return decidedModel
	}
	return model
}

func routeUsageInputTokens(provider string, report router.RouteUsageReport) int {
	if providers.FamilyFor(provider) == providers.FamilyAnthropic {
		return report.InputTokens
	}
	return min(report.InputTokens+report.CacheReadInputTokens+report.CacheCreationInputTokens, math.MaxInt32)
}
