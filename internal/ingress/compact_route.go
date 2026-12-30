package ingress

import (
	"cmp"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/armid"
)

type CompactRouteFields struct {
	Model    string
	Thinking router.RouteThinkingType
	Effort   string
}

func CompactRouteDecision(endpoint router.TranslationEndpoint, body []byte, decision router.Decision) CompactRouteFields {
	model, armEffort := armid.SplitEffort(decision.Model)
	thinking, effort := router.RouteThinkingOff(router.Lookup(model), reasoningDisabled(endpoint, body), cmp.Or(decision.Effort, armEffort))
	fields := CompactRouteFields{Model: model, Thinking: thinking}
	if router.IsValidEffort(effort) {
		fields.Effort = router.CanonicalizeEffort(effort)
	}
	return fields
}

func reasoningDisabled(endpoint router.TranslationEndpoint, body []byte) bool {
	switch endpoint {
	case router.EndpointAnthropicMessages:
		return jsonpath.GetBytes(body, "thinking.type").String() == string(router.RouteThinkingDisabled)
	case router.EndpointOpenAIChat:
		return jsonpath.GetBytes(body, "reasoning_effort").String() == "none"
	case router.EndpointOpenAIResponses:
		return jsonpath.GetBytes(body, "reasoning.effort").String() == "none"
	default:
		return false
	}
}
