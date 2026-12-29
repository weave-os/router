package translate

import (
	"strings"

	"weave-os/router/internal/jsonpath"
)

func geminiResponsePart(part jsonpath.Result) (jsonpath.Result, bool) {
	response := geminiPartField(part, "functionResponse", "function_response")
	return response, response.Exists()
}

func geminiCallPart(part jsonpath.Result) (jsonpath.Result, bool) {
	call := geminiPartField(part, "functionCall", "function_call")
	return call, call.Exists()
}

func geminiPartsHaveToolResult(parts jsonpath.Result) bool {
	found := false
	parts.ForEach(func(_, part jsonpath.Result) bool {
		if _, ok := geminiResponsePart(part); ok {
			found = true
			return false
		}
		return true
	})
	return found
}

func geminiPartsHaveToolCall(parts jsonpath.Result) bool {
	found := false
	parts.ForEach(func(_, part jsonpath.Result) bool {
		if _, ok := geminiCallPart(part); ok {
			found = true
			return false
		}
		return true
	})
	return found
}

func geminiPartsHaveSpokenText(parts jsonpath.Result) bool {
	found := false
	parts.ForEach(func(_, part jsonpath.Result) bool {
		if part.Get("thought").Bool() {
			return true
		}
		if part.Get("text").String() != "" {
			found = true
			return false
		}
		return true
	})
	return found
}

func geminiPartsTextWithoutThoughts(parts jsonpath.Result) string {
	if !parts.IsArray() {
		return ""
	}
	var b strings.Builder
	parts.ForEach(func(_, part jsonpath.Result) bool {
		if part.Get("thought").Bool() {
			return true
		}
		text := part.Get("text").String()
		if text == "" {
			return true
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(text)
		return true
	})
	return b.String()
}

func geminiToolResultTurn(parts jsonpath.Result) bool {
	if !geminiPartsHaveToolResult(parts) {
		return false
	}
	return !geminiPartsHaveToolCall(parts) && !geminiPartsHaveSpokenText(parts)
}
