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
	requested := router.CanonicalizeEffort(requestedEffort(endpoint, body))
	if !router.IsValidEffort(requested) {
		return ""
	}
	return translate.ClampReasoningLevel(caps, requested)
}

func requestedEffort(endpoint router.TranslationEndpoint, body []byte) string {
	if endpoint == router.EndpointGeminiGenerate {
		return geminiReasoningLevel(translate.ParseReasoningIntent(translate.FormatGemini, body))
	}
	return gjson.GetBytes(body, requestedEffortPaths[endpoint]).String()
}

func geminiReasoningLevel(intent translate.ReasoningIntent) string {
	if intent.Kind == translate.ReasoningLevel {
		return intent.Level
	}
	return ""
}
