package translate

func appendResponsesMessages(messages, next []map[string]any) []map[string]any {
	for _, msg := range next {
		if coalesceResponsesToolCall(messages, msg) {
			continue
		}
		messages = append(messages, msg)
	}
	return messages
}

func coalesceResponsesToolCall(messages []map[string]any, msg map[string]any) bool {
	if len(messages) == 0 || msg["role"] != "assistant" {
		return false
	}
	if content, hasContent := msg["content"]; hasContent && content != "" {
		return false
	}
	incoming, ok := msg["tool_calls"].([]map[string]any)
	if !ok || len(incoming) == 0 {
		return false
	}
	prev := messages[len(messages)-1]
	if prev["role"] != "assistant" {
		return false
	}
	existing, ok := prev["tool_calls"].([]map[string]any)
	if !ok {
		return false
	}
	prev["tool_calls"] = append(existing, incoming...)
	return true
}
