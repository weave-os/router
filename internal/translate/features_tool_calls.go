package translate

import "weave-os/router/internal/jsonpath"

func countAnthropicAssistantToolCalls(content jsonpath.Result) int {
	if !content.IsArray() {
		return 0
	}
	total := 0
	content.ForEach(func(_, block jsonpath.Result) bool {
		switch block.Get("type").String() {
		case "tool_use", "server_tool_use", "mcp_tool_use":
			total++
		}
		return true
	})
	return total
}

func countOpenAIAssistantToolCalls(message jsonpath.Result) int {
	total := 0
	toolCalls := message.Get("tool_calls")
	if toolCalls.IsArray() {
		toolCalls.ForEach(func(_, toolCall jsonpath.Result) bool {
			if toolCall.IsObject() {
				total++
			}
			return true
		})
	}
	if total == 0 && message.Get("function_call").IsObject() {
		return 1
	}
	return total
}

func countGeminiAssistantToolCalls(parts jsonpath.Result) int {
	if !parts.IsArray() {
		return 0
	}
	total := 0
	parts.ForEach(func(_, part jsonpath.Result) bool {
		if part.Get("functionCall").IsObject() || part.Get("function_call").IsObject() {
			total++
		}
		return true
	})
	return total
}
