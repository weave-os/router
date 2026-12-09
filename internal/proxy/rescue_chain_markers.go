package proxy

import (
	"cmp"
	"context"
	"net/http"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/routingpolicy"

	"weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/subscriptions"
	"weave-os/router/internal/translate"
)

type rescueMarkers struct {
	strategyPorts   continuity.StrategyPorts
	header          http.Header
	routeRes        routingpolicy.TurnRoute
	usageObserver   *usage.Observer
	sessionLeftPlan func(context.Context, subscriptions.Provider) bool
}

var _ dispatch.RescueMarkers = rescueMarkers{}

func (m rescueMarkers) SubscriptionTarget(ctx context.Context, picked, target router.Decision, pickedMarker string) string {
	if m.sessionAlreadyOffPickedPlan(ctx, picked, target) {
		return switchMarkerFor(m.strategyPorts, ctx, m.header, m.routeRes, cmp.Or(routingReasonShort(m.routeRes), markerReasonBestPick), target.Model)
	}
	return subscriptionTargetMarker(m.strategyPorts, ctx, m.header, m.routeRes, picked, target, pickedMarker)
}

func (m rescueMarkers) sessionAlreadyOffPickedPlan(ctx context.Context, picked, target router.Decision) bool {
	if m.sessionLeftPlan == nil || target.Model == picked.Model {
		return false
	}
	if _, failed := lastFailureOn(attemptTraceFromContext(ctx), picked.Model); failed {
		return false
	}
	pickedPool, pickedCompatible := credentials.ManagedSubscriptionProviderFromUpstream(picked.Provider, picked.Model)
	targetPool, targetCompatible := credentials.ManagedSubscriptionProviderFromUpstream(target.Provider, target.Model)
	if !pickedCompatible || !targetCompatible || pickedPool == targetPool || !m.sessionLeftPlan(ctx, pickedPool) {
		return false
	}
	prior := m.routeRes.PriorServedModel
	return prior != "" && modelOnHeldPool(candidates.BaseModelOf(prior), func(pool subscriptions.Provider) bool { return pool == targetPool })
}

func (m rescueMarkers) Sibling(ctx context.Context, failedModel, siblingModel string) string {
	return siblingMarkerFor(m.strategyPorts, ctx, m.header, m.routeRes, failedModel, siblingModel)
}

func (m rescueMarkers) CyberRefusal(ctx context.Context, targetModel string) string {
	return suppressMarkerIfRequested(ctx, m.header, modelSelectionMarkerForRequest(m.strategyPorts, ctx, m.routeRes, cyberRefusalRoutingMarkerFor(m.routeRes, targetModel), targetModel, markerReasonCyberRefusal))
}

func (m rescueMarkers) EarlyStop(ctx context.Context, targetModel string) string {
	return suppressMarkerIfRequested(ctx, m.header, modelSelectionMarkerForRequest(m.strategyPorts, ctx, m.routeRes, siblingRoutingMarkerFor(m.routeRes, markerReasonEarlyStop, targetModel), targetModel, markerReasonEarlyStop))
}

func (m rescueMarkers) Baseline(ctx context.Context, baselineModel string) string {
	return suppressMarkerIfRequested(ctx, m.header, modelSelectionMarkerForRequest(m.strategyPorts, ctx, m.routeRes, baselineRoutingMarkerFor(m.routeRes, baselineModel), baselineModel, markerReasonBaseline))
}

func (m rescueMarkers) WithFailureDetail(ctx context.Context, marker string) string {
	return withRescueDetail(marker, lastFailureDetail(attemptTraceFromContext(ctx)))
}

func (m rescueMarkers) ClaudeNotice(ctx context.Context, model, marker string) translate.RouterNotice {
	return routerNoticeForRequest(ctx, m.header, subscriptions.ProviderClaude, model, marker)
}

func (m rescueMarkers) WithOwnClaudeRejectionNudge(ctx context.Context) context.Context {
	return withOwnClaudeRejectionNudge(ctx, m.header, m.usageObserver)
}
