package translate

import "weave-os/router/internal/jsonpath"

func writeOpenAIChatTurns(jw *jsonWriter, messages jsonpath.Result) {
	var pendingUsers []jsonpath.Result
	flushUsers := func() {
		for _, msg := range pendingUsers {
			writeOpenAIUserFromAnthropic(jw, msg)
		}
		pendingUsers = pendingUsers[:0]
	}
	messages.ForEach(func(_, msg jsonpath.Result) bool {
		role := msg.Get("role").String()
		switch role {
		case "assistant":
			flushUsers()
			writeOpenAIAssistantFromAnthropic(jw, msg)
		default:
			content := msg.Get("content")
			if content.IsArray() {
				content.ForEach(func(_, block jsonpath.Result) bool {
					if block.Get("type").String() == "tool_result" {
						jw.Raw(buildOpenAIToolResultMessage(block))
					}
					return true
				})
			}
			pendingUsers = append(pendingUsers, msg)
		}
		return true
	})
	flushUsers()
}
