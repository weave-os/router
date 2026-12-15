package translate

import "github.com/tidwall/gjson"

func writeOpenAIChatTurns(jw *jsonWriter, messages gjson.Result, replay *openAIReasoningReplay) {
	var pendingUsers []gjson.Result
	flushUsers := func() {
		for _, msg := range pendingUsers {
			writeOpenAIUserFromAnthropic(jw, msg)
		}
		pendingUsers = pendingUsers[:0]
	}
	messages.ForEach(func(_, msg gjson.Result) bool {
		replayReasoning := replay.next()
		role := msg.Get("role").String()
		switch role {
		case "assistant":
			flushUsers()
			writeOpenAIAssistantFromAnthropic(jw, msg, replayReasoning)
		default:
			content := msg.Get("content")
			if content.IsArray() {
				content.ForEach(func(_, block gjson.Result) bool {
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
