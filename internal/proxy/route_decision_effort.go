package proxy

import (
	"github.com/tidwall/gjson"

	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

var requestedEffortPaths = map[router.TranslationEndpoint]string{
	router.EndpointAnthropicMessages: "output_config.effort",
	router.EndpointOpenAIChat:        "reasoning_effort",
	router.EndpointOpenAIResponses:   "reasoning.effort",
}

func routeDecisionEffort(endpoint router.TranslationEndpoint, body []byte, caps router.ModelSpec, resolved string) string {
	if resolved != "" {
		return resolved
	}
	path, ok := requestedEffortPaths[endpoint]
	if !ok {
		return ""
	}
	requested := router.CanonicalizeEffort(gjson.GetBytes(body, path).String())
	if !router.IsValidEffort(requested) {
		return ""
	}
	return translate.ClampReasoningLevel(caps, requested)
}
