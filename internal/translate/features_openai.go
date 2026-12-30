package translate

import (
	"strings"

	"weave-os/router/internal/jsonpath"
)

func (e *RequestEnvelope) openAIRoutingFeatures() RoutingFeatures {
	messages := jsonpath.BorrowBytes(e.body, "messages")

	var promptBuilder strings.Builder
	var (
		messageCount           int
		assistantToolCallCount int
		lastMessage            jsonpath.Result
		onlyUserBuilder        strings.Builder
	)
	messages.ForEach(func(_, message jsonpath.Result) bool {
		messageCount++
		content := message.Get("content")
		appendText(&promptBuilder, openAIContentTextGJSON(content))
		lastMessage = message
		switch message.Get("role").String() {
		case "user":
			if text := openAIContentTextGJSON(content); text != "" {
				appendText(&onlyUserBuilder, text)
			}
		case "assistant":
			assistantToolCallCount += countOpenAIAssistantToolCalls(message)
		}
		return true
	})
	promptText := promptBuilder.String()

	imageCount := e.ImageCount()
	features := RoutingFeatures{
		Tokens:                 len(promptText) / 4,
		Model:                  e.Model(),
		HasTools:               e.HasTools(),
		HasImages:              imageCount > 0,
		ImageCount:             imageCount,
		PromptText:             promptText,
		MessageCount:           messageCount,
		AssistantToolCallCount: assistantToolCallCount,
		MaxTokens:              openAIMaxTokens(e.body),
	}

	if messageCount > 0 {
		features.LastKind = classifyLastMessageOpenAI(lastMessage.Get("role").String())
		features.LastPreview = previewText(openAIContentTextGJSON(lastMessage.Get("content")))
	}

	if onlyUserBuilder.Len() > 0 {
		features.OnlyUserMessageText = onlyUserBuilder.String()
	}

	return features
}
