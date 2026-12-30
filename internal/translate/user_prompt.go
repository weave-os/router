package translate

import (
	"strings"

	"weave-os/router/internal/jsonpath"
)

func (e *RequestEnvelope) EndsWithUserPrompt() bool {
	if e.format == FormatGemini {
		return geminiEndsWithUserPrompt(e.body)
	}
	switch e.format {
	case FormatAnthropic, FormatOpenAI:
	default:
		return false
	}
	msgs := jsonpath.BorrowBytes(e.structuralBody(), "messages")
	if !msgs.IsArray() {
		return false
	}
	all := msgs.Array()
	sawTypedText := false
	for i := len(all) - 1; i >= 0; i-- {
		switch all[i].Get("role").String() {
		case "user":
			answersToolCall, text := userTurnText(all[i].Get("content"))
			if answersToolCall {
				return false
			}
			if !isOnlyKnownInjectedText(text) {
				sawTypedText = true
			}
		case "tool":
			return false
		case "assistant":
			return sawTypedText && !assistantCallsTools(all[i])
		}
	}
	return sawTypedText
}

func geminiEndsWithUserPrompt(body []byte) bool {
	contents := jsonpath.GetBytes(body, "contents").Array()
	sawTypedText := false
	for i := len(contents) - 1; i >= 0; i-- {
		if contents[i].Get("role").String() == "model" {
			return sawTypedText
		}
		for _, part := range contents[i].Get("parts").Array() {
			if _, ok := geminiResponsePart(part); ok {
				return false
			}
			if !isOnlyKnownInjectedText(part.Get("text").String()) {
				sawTypedText = true
			}
		}
	}
	return sawTypedText
}

func userTurnText(content jsonpath.Result) (answersToolCall bool, text string) {
	if content.Type == jsonpath.String {
		return false, content.String()
	}
	if !content.IsArray() {
		return false, ""
	}
	var b strings.Builder
	content.ForEach(func(_, block jsonpath.Result) bool {
		switch block.Get("type").String() {
		case "tool_result":
			answersToolCall = true
			return false
		case "text":
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(block.Get("text").String())
		}
		return true
	})
	return answersToolCall, b.String()
}

func assistantCallsTools(assistant jsonpath.Result) bool {
	if toolCalls := assistant.Get("tool_calls"); toolCalls.IsArray() && len(toolCalls.Array()) > 0 {
		return true
	}
	content := assistant.Get("content")
	if !content.IsArray() {
		return false
	}
	for _, block := range content.Array() {
		if block.Get("type").String() == "tool_use" {
			return true
		}
	}
	return false
}
