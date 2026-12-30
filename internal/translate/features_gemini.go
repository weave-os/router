package translate

import (
	"strings"

	"weave-os/router/internal/jsonpath"
)

func (e *RequestEnvelope) geminiRoutingFeatures() RoutingFeatures {
	contents := jsonpath.GetBytes(e.body, "contents")

	var b strings.Builder
	appendText(&b, geminiSystemText(e.body))

	var (
		msgCount               int
		assistantToolCallCount int
		lastMsg                jsonpath.Result
		onlyUserB              strings.Builder
	)
	contents.ForEach(func(_, msg jsonpath.Result) bool {
		msgCount++
		parts := msg.Get("parts")
		appendText(&b, geminiPartsText(parts))
		lastMsg = msg
		switch msg.Get("role").String() {
		case "user":
			if text := geminiPartsText(parts); text != "" {
				appendText(&onlyUserB, text)
			}
		case "model":
			assistantToolCallCount += countGeminiAssistantToolCalls(parts)
		}
		return true
	})
	text := b.String()

	imageCount := e.ImageCount()
	feats := RoutingFeatures{
		Tokens:                 len(text) / 4,
		Model:                  e.Model(),
		HasTools:               e.HasTools(),
		HasImages:              imageCount > 0,
		ImageCount:             imageCount,
		PromptText:             text,
		MessageCount:           msgCount,
		AssistantToolCallCount: assistantToolCallCount,
		MaxTokens:              intGJSON(jsonpath.GetBytes(e.body, "generationConfig.maxOutputTokens")),
	}

	if msgCount > 0 {
		feats.LastKind = classifyLastMessageGemini(lastMsg)
		feats.LastPreview = previewText(geminiPartsText(lastMsg.Get("parts")))
	}

	if onlyUserB.Len() > 0 {
		feats.OnlyUserMessageText = onlyUserB.String()
	}

	return feats
}

func classifyLastMessageGemini(msg jsonpath.Result) string {
	parts := msg.Get("parts")
	role := msg.Get("role").String()
	if !parts.IsArray() {
		if role == "model" {
			return "assistant"
		}
		return "user_prompt"
	}
	if role == "model" {
		if geminiToolResultTurn(parts) {
			return "tool_result"
		}
		return "assistant"
	}
	if geminiPartsHaveToolResult(parts) {
		return "tool_result"
	}
	return "user_prompt"
}

func geminiSystemText(body []byte) string {
	parts := jsonpath.GetBytes(body, "systemInstruction.parts")
	if !parts.IsArray() {

		text := jsonpath.GetBytes(body, "systemInstruction.text")
		if text.Exists() {
			return text.String()
		}
		return ""
	}
	var b strings.Builder
	parts.ForEach(func(_, part jsonpath.Result) bool {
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

func geminiPartsText(parts jsonpath.Result) string {
	if !parts.IsArray() {
		return ""
	}
	var b strings.Builder
	parts.ForEach(func(_, part jsonpath.Result) bool {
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

func geminiImageCount(body []byte) int {
	count := 0
	jsonpath.GetBytes(body, "contents").ForEach(func(_, content jsonpath.Result) bool {
		content.Get("parts").ForEach(func(_, part jsonpath.Result) bool {
			if part.Get("inlineData").Exists() || part.Get("inline_data").Exists() ||
				part.Get("fileData").Exists() || part.Get("file_data").Exists() {
				count++
			}
			return true
		})
		return true
	})
	return count
}

func geminiLastUserMessage(body []byte) LastUserMessageInfo {
	contents := jsonpath.GetBytes(body, "contents")
	if !contents.IsArray() {
		return LastUserMessageInfo{}
	}
	var lastUser jsonpath.Result
	lastUserIsToolResult := false
	contents.ForEach(func(_, msg jsonpath.Result) bool {
		switch {
		case msg.Get("role").String() == "user":
			lastUser = msg
			lastUserIsToolResult = false
		case geminiToolResultTurn(msg.Get("parts")):
			lastUser = msg
			lastUserIsToolResult = true
		}
		return true
	})
	if !lastUser.Exists() {
		return LastUserMessageInfo{}
	}
	parts := lastUser.Get("parts")
	if !parts.IsArray() {
		return LastUserMessageInfo{}
	}
	info := LastUserMessageInfo{}
	var b strings.Builder
	parts.ForEach(func(_, part jsonpath.Result) bool {
		if response, ok := geminiResponsePart(part); ok {
			info.HasToolResult = true
			info.ToolResultCount++
			info.ToolResultBytes += len(response.Raw)
			return true
		}
		if lastUserIsToolResult && part.Get("thought").Bool() {
			return true
		}
		text := part.Get("text").String()
		if text == "" {
			return true
		}
		info.HasText = true
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(text)
		return true
	})
	if info.HasText {
		info.Text = b.String()
	}
	return info
}

func geminiFirstUserMessageText(body []byte) string {
	contents := jsonpath.GetBytes(body, "contents")
	if !contents.IsArray() {
		return ""
	}
	var firstUser jsonpath.Result
	contents.ForEach(func(_, msg jsonpath.Result) bool {
		if msg.Get("role").String() == "user" {
			firstUser = msg
			return false
		}
		return true
	})
	if !firstUser.Exists() {
		return ""
	}
	return geminiPartsText(firstUser.Get("parts"))
}
