package translate

import "weave-os/router/internal/jsonpath"

func (e *RequestEnvelope) HasUnsignedToolCallHistory() bool {
	if e == nil {
		return false
	}
	switch e.format {
	case FormatAnthropic:
		return anthropicHasUnsignedToolUse(e.body)
	case FormatOpenAI:
		return openAIHasUnsignedToolCalls(e.body)
	case FormatGemini:
		return geminiHasUnsignedFunctionCall(e.body)
	default:
		return false
	}
}

func anthropicHasUnsignedToolUse(body []byte) bool {
	found := false
	jsonpath.BorrowBytes(body, "messages").ForEach(func(_, msg jsonpath.Result) bool {
		if msg.Get("role").String() != "assistant" {
			return true
		}
		msg.Get("content").ForEach(func(_, block jsonpath.Result) bool {
			if block.Get("type").String() == "tool_use" && extractThoughtSignature(block) == "" {
				found = true
				return false
			}
			return true
		})
		return !found
	})
	return found
}

func openAIHasUnsignedToolCalls(body []byte) bool {
	found := false
	jsonpath.BorrowBytes(body, "messages").ForEach(func(_, msg jsonpath.Result) bool {
		if msg.Get("role").String() != "assistant" {
			return true
		}
		msg.Get("tool_calls").ForEach(func(_, tc jsonpath.Result) bool {
			if extractThoughtSignature(tc) == "" {
				found = true
				return false
			}
			return true
		})
		return !found
	})
	return found
}

func geminiHasUnsignedFunctionCall(body []byte) bool {
	found := false
	jsonpath.GetBytes(body, "contents").ForEach(func(_, content jsonpath.Result) bool {
		if content.Get("role").String() != "model" {
			return true
		}
		content.Get("parts").ForEach(func(_, part jsonpath.Result) bool {
			if part.Get("functionCall").Exists() && part.Get("thoughtSignature").String() == "" {
				found = true
				return false
			}
			return true
		})
		return !found
	})
	return found
}
