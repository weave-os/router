package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/conversation"
	"weave-os/router/internal/credentials"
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
	routeDecision := routeDecisionFromHistory(forced, routingpolicy.StrategyForTurnRoute(res), sessionpin.RouteDecisionForceHistory)
	if routingpolicy.NewForceModelPins(store, now).LoadHistory(ctx, res.SessionKey, res.PinRole).PinnedUntil.IsZero() {
		return sessionpin.RouteDecision{}, false
	}
	return routeDecision, true
}

func routeDecisionFromHistory(rec continuity.TurnHistoryRecord, strategy router.Strategy, target sessionpin.RouteDecisionTarget) sessionpin.RouteDecision {
	return sessionpin.RouteDecision{
		InstallationID: rec.InstallationID, SessionKey: rec.SessionKey, PinRole: rec.PinRole, Target: target, Strategy: strategy,
		DecidedModel: rec.Usage.ServedModel, DecidedProvider: rec.Usage.ServedProvider, DecidedAt: rec.Usage.EndedAt.Truncate(time.Microsecond),
		PriorServedModel: rec.Usage.PriorServedModel, SessionEverSwitched: rec.Usage.SessionEverSwitched,
		MessageCount: rec.Usage.MessageCount, CacheWriteTTL: rec.Usage.CacheWriteTTL,
	}
}

func issueRouteUsageToken(ctx context.Context, tokens conversation.RouteUsageTokens, store sessionpin.Store, routeDecision sessionpin.RouteDecision) string {
	decisions, ok := store.(sessionpin.RouteDecisionStore)
	if !ok {
		return ""
	}
	routeDecision.RouteID = uuid.New()
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), routeDecisionWriteBudget)
	defer cancel()
	log := observability.FromContext(ctx)
	if err := decisions.InsertRouteDecision(writeCtx, routeDecision, conversation.RouteUsageTokenTTL); err != nil {
		log.Warn("Route decision write failed; returning the decision without a route token", "event", "route_decision_write_failed", "err", err)
		return ""
	}
	token, err := tokens.Mint(routeDecision.RouteID)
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
	routeDecision, found, err := decisions.ConsumeRouteDecision(ctx, routeID, installationID)
	switch {
	case errors.Is(err, sessionpin.ErrRouteDecisionInstallationMismatch):
		return false, router.ErrRouteUsageTokenInvalid
	case err != nil:
		return false, err
	case !found:
		return false, nil
	}
	err = linkRouteResponseSession(withRouteDecisionGatewaySession(ctx, routeDecision), s.pinStore, routeDecision, report.ResponseID)
	var applied bool
	if err == nil {
		applied, err = r.applyRouteUsage(ctx, routeDecision, report, routeUsageCaller{})
	}
	settle := decisions.CompleteRouteDecision
	if err != nil {
		settle = decisions.ReleaseRouteDecision
	}
	if settleErr := settle(context.WithoutCancel(ctx), routeID, installationID); settleErr != nil {
		observability.FromContext(ctx).Warn("Failed to settle route decision claim; it is retried after the claim lease", "err", settleErr)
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

func withRouteDecisionGatewaySession(ctx context.Context, routeDecision sessionpin.RouteDecision) context.Context {
	if gateway, ok := requestcontext.UpstreamGatewayFrom(ctx); ok && gateway.SessionID == "" {
		return requestcontext.WithUpstreamGateway(ctx, requestcontext.UpstreamGatewaySession{Asserted: sessionKeyHex(routeDecision.SessionKey)}, nil)
	}
	return ctx
}

type routeUsageCaller struct{ apiKeyID, userID string }

func (r RouteUsageRecorder) applyRouteUsage(ctx context.Context, routeDecision sessionpin.RouteDecision, report router.RouteUsageReport, caller routeUsageCaller) (bool, error) {
	s := r.s
	if s.pinStore == nil || (routeDecision.Target == sessionpin.RouteDecisionSwitchHistory && s.strategyPorts.History == nil) {
		return false, nil
	}
	ctx = withRouteDecisionGatewaySession(ctx, routeDecision)
	servedModel, servedProvider, bindingKept := routeUsageServedBinding(ctx, s.routableUniverse(), s.enabledProvidersForRequest(ctx, providers.ProviderAnthropic, nil), planProvidersForRequest(ctx, s, nil), routeDecision, report)
	if !bindingKept {
		report.AppliedEffort = ""
	}
	usage := sessionpin.Usage{
		ServedModel: servedModel, ServedProvider: servedProvider,
		InputTokens: routeUsageInputTokens(servedProvider, report), CachedReadTokens: report.CacheReadInputTokens, CachedWriteTokens: report.CacheCreationInputTokens, OutputTokens: report.OutputTokens,
		OutputLimitReached: report.OutputLimitReached,
		PriorServedModel:   routeDecision.PriorServedModel, SessionEverSwitched: routeDecision.SessionEverSwitched,
		MessageCount: routeDecision.MessageCount, CacheWriteTTL: routeDecision.CacheWriteTTL,
	}
	usage.PromptTokens = servedPromptTokens(usage.ServedProvider, usage.InputTokens, usage.CachedReadTokens, usage.CachedWriteTokens)
	var applied bool
	var err error
	if routeDecision.Target == sessionpin.RouteDecisionForceHistory {
		applied, err = recordForcedRouteUsage(ctx, s.pinStore, s.clock.Now(), routeDecision, usage)
	} else {
		rows := routingpolicy.NewSessionPins(s.pinStore, s.clock.Now, routeDecision.Strategy).HistoryRows()
		applied, err = s.strategyPorts.History.RecordRouteUsage(routingpolicy.StrategyContext(ctx, routeDecision.Strategy), rows, continuity.RouteUsageRecord{
			SessionKey: routeDecision.SessionKey, PinRole: routeDecision.PinRole, DecidedModel: routeDecision.DecidedModel, DecidedAt: routeDecision.DecidedAt, Usage: usage,
		})
	}
	if err != nil {
		return applied, err
	}
	now := s.clock.Now()
	if params, spanFields, ok := turnrecord.BuildRouteUsageParams(turnrecord.RouteUsageParamsInput{
		InstallationID:   routeDecision.InstallationID,
		SessionKey:       routeDecision.SessionKey[:],
		PinRole:          routeDecision.PinRole,
		Strategy:         string(routeDecision.Strategy),
		ServedProvider:   usage.ServedProvider,
		OriginalBinding:  bindingKept && servedModel == routeDecision.DecidedModel && servedProvider == routeDecision.DecidedProvider,
		PriorServedModel: routeDecision.PriorServedModel,
		DecidedAt:        routeDecision.DecidedAt,
		Now:              now,
		FallbackAPIKeyID: caller.apiKeyID,
		FallbackUserID:   caller.userID,
		TelemetryPayload: routeDecision.Telemetry,
		Usage:            usage,
		Report:           report,
	}); ok {
		s.fireTelemetry(ctx, params)
		if recorder := s.newTelemetryRecorder(); recorder != nil {
			externalID, _ := ctx.Value(requestcontext.ExternalIDContextKey{}).(string)
			recorder.Record(routeUsageSpan(externalID, params, spanFields, now))
			recorder.Flush()
		}
	}
	return applied, nil
}

func recordForcedRouteUsage(ctx context.Context, store sessionpin.Store, now time.Time, routeDecision sessionpin.RouteDecision, usage sessionpin.Usage) (bool, error) {
	if usage.InputTokens == 0 && usage.OutputTokens == 0 && usage.CachedReadTokens == 0 && usage.CachedWriteTokens == 0 {
		return false, nil
	}
	usage.Strategy = routeDecision.Strategy
	usage.EndedAt = now
	err := store.UpdateUsage(ctx, routeDecision.SessionKey, routingpolicy.ForceModelHistoryRole(routeDecision.PinRole), usage)
	return err == nil, err
}

func routeUsageServedBinding(ctx context.Context, roster, enabled, planProviders map[string]struct{}, routeDecision sessionpin.RouteDecision, report router.RouteUsageReport) (string, string, bool) {
	custom := credentials.CustomBindings(credentials.ExternalKeysFromContext(ctx))
	model, provider, reportedModelKept := routeUsageReportedBinding(ctx, roster, enabled, planProviders, custom, routeDecision, report.Model)
	if !reportedModelKept || report.InvalidServedBy {
		return model, provider, false
	}
	if report.ServedBy == "" || report.ServedBy == provider {
		return model, provider, true
	}
	if _, ok := enabled[report.ServedBy]; !ok {
		return model, provider, false
	}
	base, _ := armid.SplitEffort(model)
	if _, ok := catalog.ResolveBindingWithCustomPreferring(base, map[string]struct{}{report.ServedBy: {}}, custom, catalog.PreferredProviderFor(base, preferredProviderForRequest(ctx), planProviders)); !ok {
		return model, provider, false
	}
	return model, report.ServedBy, true
}

func routeUsageReportedBinding(ctx context.Context, roster, enabled, planProviders map[string]struct{}, custom map[string][]string, routeDecision sessionpin.RouteDecision, reported string) (string, string, bool) {
	decided, _ := armid.SplitEffort(routeDecision.DecidedModel)
	aliases := requestcontext.RouteDecisionModelAliasesFromContext(ctx)
	model := router.StripDateSuffix(returnedModelNameResolver(aliases, credentials.GatewayModelAliasMaps(credentials.ExternalKeysFromContext(ctx)))(strings.TrimSpace(reported)))
	if model == decided {
		return routeDecision.DecidedModel, routeDecision.DecidedProvider, true
	}
	var telemetry turnrecord.RouteUsageTelemetry
	if len(routeDecision.Telemetry) > 0 {
		if err := json.Unmarshal(routeDecision.Telemetry, &telemetry); err != nil {
			observability.FromContext(ctx).Warn("Failed to decode route usage telemetry", "err", err)
			telemetry.OptedInModels = nil
		}
	}
	models, _, _ := routeDecisionModels(ctx, roster, telemetry.OptedInModels)
	fallbacks := router.RouteDecisionModelsAllowedBy(models, allowedModelsForRequest(ctx))
	if !slices.Contains(fallbacks, model) {
		return routeDecision.DecidedModel, routeDecision.DecidedProvider, false
	}
	binding, ok := catalog.ResolveBindingPreferringInstallation(model, routeDecision.DecidedProvider, enabled, custom, catalog.PreferredProviderFor(model, preferredProviderForRequest(ctx), planProviders))
	if !ok {
		return routeDecision.DecidedModel, routeDecision.DecidedProvider, false
	}
	return model, binding.Provider, true
}

func routeUsageInputTokens(provider string, report router.RouteUsageReport) int {
	if providers.FamilyFor(provider) == providers.FamilyAnthropic {
		return report.InputTokens
	}
	return min(report.InputTokens+report.CacheReadInputTokens+report.CacheCreationInputTokens, math.MaxInt32)
}
