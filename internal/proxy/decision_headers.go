package proxy

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"weave-os/router/internal/conversation"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/planner"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/sse"
	"weave-os/router/internal/translate"
)

func routedPreludeBuffer(w http.ResponseWriter, route routingpolicy.TurnRoute, history []router.ConversationMessage) *preludeBuffer {
	buf := newPreludeBuffer(w)
	buf.OnSuccessHeaders = switchHeaders(route, history)
	return buf
}

func switchHeaders(route routingpolicy.TurnRoute, history []router.ConversationMessage) func(http.Header, string) {
	prior := candidates.BaseModelOf(route.PriorServedModel)
	if prior == "" || route.SuggestionMode || (route.TurnType != turntype.MainLoop && route.TurnType != turntype.ToolResult) {
		return nil
	}
	picked := route.Decision.Model
	reason := selectedSwitchReason(route)
	switchContext := ""
	if route.PrefixTrimmed {
		switchContext = "history_trimmed"
	}
	for _, message := range history {
		if message.Role == "user" && strings.HasPrefix(message.Text, conversation.ClientCompactContinuationPrefix) {
			switchContext = "compact_continuation"
			break
		}
	}
	return func(h http.Header, model string) {
		h.Del(requestcontext.HeaderRouterSwitchReason)
		h.Del(requestcontext.HeaderRouterSwitchContext)
		if model == "" || model == prior {
			return
		}
		attemptReason := reason
		if model != picked {
			attemptReason = "fallback"
		}
		h.Set(requestcontext.HeaderRouterSwitchReason, attemptReason)
		if switchContext != "" {
			h.Set(requestcontext.HeaderRouterSwitchContext, switchContext)
		}
	}
}

func selectedSwitchReason(route routingpolicy.TurnRoute) string {
	switch {
	case route.UserForced:
		return "force_model"
	case route.ForcedPinDropped:
		return "forced_pin_dropped"
	case route.StickyHit && (route.Decision.Model == route.PinModel || route.PinTier == "postgres_reanchor"):
		return "session_pin"
	case route.PlannerDecision.Evaluated() && route.PlannerDecision.Outcome == planner.OutcomeSwitch && route.Decision.Model == route.Fresh.Model:
		return route.PlannerDecision.Reason
	}
	return "route_selection"
}

func setDecisionHeaders(h http.Header, decision router.Decision) {
	h.Set(requestcontext.HeaderRouterDecision, decision.Reason)
	h.Set(requestcontext.HeaderRouterProvider, decision.Provider)
	h.Set(requestcontext.HeaderRouterModel, decision.Model)
	h.Set(requestcontext.HeaderRouterContextWindow, strconv.Itoa(candidates.ContextWindow(decision.Model, decision.Provider)))
}

func anthropicStreamSink(w http.ResponseWriter, keepaliveInterval time.Duration, footer func() string) (http.ResponseWriter, *streamCostWriter, func()) {
	streamCost := newStreamCostWriter(w)
	var sink http.ResponseWriter = streamCost
	closeKeepalive := func() {}
	if keepaliveInterval > 0 {
		keepalive := sse.NewKeepaliveWriter(sink, ingress.AnthropicPingFrame, keepaliveInterval)
		closeKeepalive = keepalive.Close
		sink = keepalive
	}
	if text := footer(); text != "" {
		sink = translate.NewAnthropicRoutingFooterWriter(sink, text)
	}
	return sink, streamCost, closeKeepalive
}
