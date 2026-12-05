package proxy

import (
	"context"
	"errors"
	"slices"
	"strings"

	"weave-os/router/internal/conversation"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/armid"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
)

func mintRouteUsageToken(ctx context.Context, tokens conversation.RouteUsageTokens, strategy router.Strategy, rec continuity.TurnHistoryRecord) string {
	token, err := tokens.Mint(conversation.RouteUsageClaims{
		InstallationID: rec.InstallationID, SessionKey: rec.SessionKey, PinRole: rec.PinRole, Strategy: strategy,
		ServedModel: rec.Usage.ServedModel, ServedProvider: rec.Usage.ServedProvider, DecidedAtMicros: rec.Usage.EndedAt.UnixMicro(),
		PriorServedModel: rec.Usage.PriorServedModel, SessionEverSwitched: rec.Usage.SessionEverSwitched,
		MessageCount: rec.Usage.MessageCount, CacheWriteTTL: rec.Usage.CacheWriteTTL,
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
	served, ok := routeUsageServedModel(ctx, claims, report.Model)
	if !ok || s.pinStore == nil || s.strategyPorts.History == nil {
		observability.FromContext(ctx).Info("Route usage not applied", "reported_model", report.Model, "model_known", ok)
		return false, nil
	}
	usage := sessionpin.Usage{
		ServedModel: served, ServedProvider: claims.ServedProvider,
		InputTokens: report.InputTokens, CachedReadTokens: report.CacheReadInputTokens, CachedWriteTokens: report.CacheCreationInputTokens, OutputTokens: report.OutputTokens,
		OutputLimitReached: report.OutputLimitReached(),
		PriorServedModel:   claims.PriorServedModel, SessionEverSwitched: claims.SessionEverSwitched,
		MessageCount: claims.MessageCount, CacheWriteTTL: claims.CacheWriteTTL,
	}
	usage.PromptTokens = servedPromptTokens(usage.ServedProvider, usage.InputTokens, usage.CachedReadTokens, usage.CachedWriteTokens)
	rows := routingpolicy.NewSessionPins(s.pinStore, s.clock.Now, claims.Strategy).HistoryRows()
	return s.strategyPorts.History.RecordRouteUsage(routingpolicy.StrategyContext(ctx, claims.Strategy), rows, continuity.RouteUsageRecord{
		SessionKey: claims.SessionKey, PinRole: claims.PinRole, DecidedModel: claims.ServedModel, DecidedAt: claims.DecidedAt(), Usage: usage,
	}), nil
}

func routeUsageServedModel(ctx context.Context, claims conversation.RouteUsageClaims, reported string) (string, bool) {
	reported = strings.TrimSpace(reported)
	decided, _ := armid.SplitEffort(claims.ServedModel)
	aliases := requestcontext.RouteDecisionModelAliasesFromContext(ctx)
	gatewayAliases := credentials.GatewayModelAliasMaps(credentials.ExternalKeysFromContext(ctx))
	model := router.StripDateSuffix(returnedModelNameResolver(aliases, gatewayAliases)(reported))
	if model == decided || reported == CompactRouteModelName(aliases, gatewayAliases, claims.ServedProvider, decided) {
		return claims.ServedModel, true
	}
	return model, slices.Contains(router.RouteDecisionModelsFor(aliases, flags.RouteDecisionModelsFrom(ctx)), model)
}
