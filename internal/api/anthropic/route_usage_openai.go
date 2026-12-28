package anthropic

import (
	"strings"

	"weave-os/router/internal/jsonpath"
)

type openAIUsageShape struct {
	inputPath    string
	cachedPath   string
	outputPath   string
	stopPath     string
	outputLimit  string
	responseKind string
}

var (
	openAIChatUsage = openAIUsageShape{
		inputPath: "prompt_tokens", cachedPath: "prompt_tokens_details.cached_tokens", outputPath: "completion_tokens",
		stopPath: "choices.0.finish_reason", outputLimit: "length",
	}
	openAIResponsesUsage = openAIUsageShape{
		inputPath: "input_tokens", cachedPath: "input_tokens_details.cached_tokens", outputPath: "output_tokens",
		stopPath: "incomplete_details.reason", outputLimit: "max_output_tokens", responseKind: "response",
	}
)

func openAIUsageShapeOf(body []byte, usage jsonpath.Result) (openAIUsageShape, bool) {
	switch {
	case usage.Get("prompt_tokens").Exists() || usage.Get("completion_tokens").Exists():
		return openAIChatUsage, true
	case usage.Get("input_tokens_details").Exists() || usage.Get("output_tokens_details").Exists() ||
		jsonpath.GetBytes(body, "object").Str == openAIResponsesUsage.responseKind:
		return openAIResponsesUsage, true
	}
	return openAIUsageShape{}, false
}

func responsesResponseID(body []byte, usage jsonpath.Result) string {
	if shape, ok := openAIUsageShapeOf(body, usage); !ok || shape != openAIResponsesUsage {
		return ""
	}
	if id := jsonpath.GetBytes(body, "id"); id.Type == jsonpath.String {
		return strings.TrimSpace(id.Str)
	}
	return ""
}

func openAIRouteUsageCounts(body []byte, usage jsonpath.Result, shape openAIUsageShape) (map[routeUsageCount]int, string, bool, string) {
	counts := map[routeUsageCount]int{}
	for _, field := range []struct {
		count routeUsageCount
		path  string
	}{{usageInputTokens, shape.inputPath}, {usageCacheReadInputTokens, shape.cachedPath}, {usageOutputTokens, shape.outputPath}} {
		count, validationMessage := usageCountAt(usage, field.path)
		if validationMessage != "" {
			return nil, "", false, validationMessage
		}
		counts[field.count] = count
	}
	if counts[usageCacheReadInputTokens] > counts[usageInputTokens] {
		return nil, "", false, "usage." + shape.cachedPath + " must not exceed usage." + shape.inputPath + "."
	}
	counts[usageInputTokens] -= counts[usageCacheReadInputTokens]
	stopReason := strings.TrimSpace(jsonpath.GetBytes(body, shape.stopPath).String())
	return counts, stopReason, stopReason == shape.outputLimit, ""
}
