package proxy

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/telemetry/turnrecord"
	"weave-os/router/internal/translate"
)

func setContextEstimateHeaders(headers http.Header, estimate, reserve int) {
	for _, name := range []string{requestcontext.HeaderRouterContextEstimate, requestcontext.HeaderRouterContextReserve, requestcontext.HeaderRouterContextEstimateKind, requestcontext.HeaderRouterContextVersion} {
		headers.Del(name)
	}
	if estimate <= 0 {
		return
	}
	headers.Set(requestcontext.HeaderRouterContextEstimate, strconv.Itoa(estimate))
	headers.Set(requestcontext.HeaderRouterContextEstimateKind, string(turnrecord.ContextEstimateApproximate))
	headers.Set(requestcontext.HeaderRouterContextVersion, strconv.Itoa(turnrecord.ContextSnapshotVersion))
	if reserve > 0 {
		headers.Set(requestcontext.HeaderRouterContextReserve, strconv.Itoa(reserve))
	}
}

func contextSnapshotJSON(headers http.Header, requestID, requestedModel string, requestedAt, recordedAt time.Time) []byte {
	return contextSnapshotJSONForDecision(headers, requestID, requestedModel, headers.Get(requestcontext.HeaderRouterModel), headers.Get(requestcontext.HeaderRouterProvider), requestedAt, recordedAt)
}

func contextSnapshotJSONForDecision(headers http.Header, requestID, requestedModel, servedModel, servedProvider string, requestedAt, recordedAt time.Time) []byte {
	return encodeContextSnapshot(contextSnapshotForDecision(headers, requestID, requestedModel, servedModel, servedProvider, requestedAt, recordedAt))
}

func contextSnapshotForDecision(headers http.Header, requestID, requestedModel, servedModel, servedProvider string, requestedAt, recordedAt time.Time) turnrecord.ContextSnapshot {
	estimate, _ := strconv.Atoi(headers.Get(requestcontext.HeaderRouterContextEstimate))
	reserve, _ := strconv.Atoi(headers.Get(requestcontext.HeaderRouterContextReserve))
	window := candidates.ContextWindow(servedModel, servedProvider)
	return turnrecord.ContextSnapshot{
		Version: turnrecord.ContextSnapshotVersion, EstimateKind: turnrecord.ContextEstimateKind(headers.Get(requestcontext.HeaderRouterContextEstimateKind)),
		EstimateTokens: estimate, ContextWindow: window, OutputReserveTokens: reserve,
		RequestedModel: requestedModel, ServedModel: servedModel, RequestID: requestID, RequestedAt: requestedAt.UTC(), RecordedAt: recordedAt.UTC(),
	}
}

func encodeContextSnapshot(snapshot turnrecord.ContextSnapshot) []byte {
	if !snapshot.Fresh(snapshot.RecordedAt) {
		return nil
	}
	encoded, _ := json.Marshal(snapshot)
	return encoded
}

func chatContextSnapshot(ctx context.Context, t *chatFinishedTurn, recordedAt time.Time) []byte {
	snapshot := contextSnapshotForDecision(t.w.Header(), t.facts.RequestID, t.feats.Model, t.decision.Model, t.decision.Provider, t.requestStart, recordedAt)
	snapshot.Route = chatRouteDiagnostics(ctx, t)
	return encodeContextSnapshot(snapshot)
}

func chatRouteDiagnostics(ctx context.Context, t *chatFinishedTurn) *turnrecord.RouteDiagnostics {
	if t.facts.Client.ClientApp != requestcontext.ClientAppCodex || t.finalProvider == "" || t.proxyStart.Before(t.requestStart) || t.proxyStart.IsZero() {
		return nil
	}
	intent := t.env.ReasoningIntent()
	if body, ok := ctx.Value(nativeResponsesBodyContextKey{}).([]byte); ok {
		intent = translate.ParseReasoningIntent(translate.FormatOpenAIResponses, body)
	}
	sent, attempted := attemptTraceFromContext(ctx).PreparedReasoningIntent(t.decision.Model, t.finalProvider)
	details := &turnrecord.RouteDiagnostics{
		RequestedEffort: diagnosticEffortLevel(intent), SentEffort: diagnosticEffortLevel(sent),
		PreDispatchMs: t.proxyStart.Sub(t.requestStart).Milliseconds(), DispatchMs: t.proxyMs,
	}
	if t.proxyErr == nil {
		details.ServedProvider = t.finalProvider
	} else if attempted {
		details.AttemptedProvider = t.finalProvider
	} else {
		return nil
	}
	return details
}

func diagnosticEffortLevel(intent translate.ReasoningIntent) string {
	switch intent.Kind {
	case translate.ReasoningDisabled:
		return "none"
	case translate.ReasoningAuto:
		return "auto"
	case translate.ReasoningBudget:
		return ""
	case translate.ReasoningLevel:
		if len(intent.Level) <= 24 {
			return intent.Level
		}
	}
	return ""
}

func conversationContextTurn(kind turntype.TurnType) bool {
	switch kind {
	case turntype.MainLoop, turntype.ToolResult, turntype.Compaction:
		return true
	default:
		return false
	}
}
