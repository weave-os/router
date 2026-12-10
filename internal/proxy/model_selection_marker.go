package proxy

import (
	"context"
	"net/http"
	"strings"
	"weave-os/router/internal/routingpolicy"

	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/turntype"
)

func routingMarkerOptedOut(ctx context.Context, h http.Header) bool {
	if hideTerminalSurfacesForRequest(ctx) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(h.Get(routingMarkerHeader))) {
	case "off", "false", "0", "none":
		return true
	}
	return false
}

func suppressMarkerIfRequested(ctx context.Context, h http.Header, marker string) string {
	if routingMarkerOptedOut(ctx, h) {
		return ""
	}
	clientApp := requestcontext.ClientIdentityFrom(ctx).ClientApp
	if clientApp == "" && h != nil {
		clientApp = requestcontext.ClientIdentityFromHeaders(h).ClientApp
	}
	if !requestcontext.SupportsRoutingMarker(clientApp) {
		return ""
	}
	return marker
}

func modelSelectionMarkerForRequest(ports continuity.StrategyPorts, ctx context.Context, res routingpolicy.TurnRoute, marker, servedModel, failoverReason string) string {
	if res.TurnType == turntype.SubAgentDispatch {
		return ""
	}
	show, _ := ctx.Value(requestcontext.InstallationShowModelSelectionReasoningContextKey{}).(bool)
	if !show || marker == "" || servedModel == "" || res.SuggestionMode || res.HardPinned ||
		isUnpinnedScoredTurn(res.TurnType) || candidates.BaseModelOf(res.PriorServedModel) == servedModel {
		return marker
	}
	lineEnd := strings.IndexByte(marker, '\n')
	if lineEnd == -1 {
		return marker
	}
	reason := modelSelectionReason(ports, res, failoverReason)
	if strings.Contains(marker[:lineEnd], " · "+reason) {
		return marker
	}
	return marker[:lineEnd] + " · " + reason + marker[lineEnd:]
}
