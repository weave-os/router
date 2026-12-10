package translate

import "github.com/tidwall/gjson"

func geminiResponsePart(part gjson.Result) (gjson.Result, bool) {
	response := geminiPartField(part, "functionResponse", "function_response")
	return response, response.Exists()
}

func geminiCallPart(part gjson.Result) (gjson.Result, bool) {
	call := geminiPartField(part, "functionCall", "function_call")
	return call, call.Exists()
}

func geminiPartsHaveToolResult(parts gjson.Result) bool {
	found := false
	parts.ForEach(func(_, part gjson.Result) bool {
		if _, ok := geminiResponsePart(part); ok {
			found = true
			return false
		}
		return true
	})
	return found
}

func geminiPartsHaveToolCall(parts gjson.Result) bool {
	found := false
	parts.ForEach(func(_, part gjson.Result) bool {
		if _, ok := geminiCallPart(part); ok {
			found = true
			return false
		}
		return true
	})
	return found
}

func geminiPartsHaveSpokenText(parts gjson.Result) bool {
	found := false
	parts.ForEach(func(_, part gjson.Result) bool {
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

func geminiToolResultTurn(parts gjson.Result) bool {
	if !geminiPartsHaveToolResult(parts) {
		return false
	}
	return !geminiPartsHaveToolCall(parts) && !geminiPartsHaveSpokenText(parts)
}
