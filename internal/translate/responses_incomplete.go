package translate

import (
	"encoding/json"
	"net/http"

	"github.com/tidwall/gjson"
)

const chatFinishReasonLength = "length"

func chatCompletionAllowsOutput(body []byte) bool {
	return chatCompletionHasUsableOutput(body) || gjson.GetBytes(body, "choices.0.finish_reason").Str == chatFinishReasonLength
}

func applyLengthIncompleteFields(out map[string]any, finishReason string) {
	if finishReason != chatFinishReasonLength {
		return
	}
	out["status"] = "incomplete"
	out["incomplete_details"] = map[string]any{"reason": "max_output_tokens"}
}

func (t *ResponsesWriter) shouldRejectEmptyStream() bool {
	return !t.hasUpstreamOutput && t.finishReason != chatFinishReasonLength
}

func (t *ResponsesWriter) ensureFinishBadge() error {
	if !t.hasUpstreamOutput {
		return nil
	}
	return t.ensureBadgeItem()
}

func formatNonStreamingResponseText(badge, contentText, footer, finishReason string, callCount int) string {
	if contentText == "" && callCount == 0 {
		return ""
	}
	text := badge + contentText
	if footer != "" && callCount == 0 && finishReason != chatFinishReasonLength && !feedbackFooterPattern.MatchString(text) {
		text += footer
	}
	return text
}

func (t *ResponsesWriter) canEmitDoneTerminal() bool {
	return t.lifecycle.OutputStarted() || t.finishReason == chatFinishReasonLength
}

func (t *ResponsesWriter) shouldFlushReasoning() bool {
	return (t.hasUpstreamOutput || t.finishReason == chatFinishReasonLength) && t.lifecycle.State() == StreamStarted
}

func (t *ResponsesWriter) effectiveStatusCode() int {
	if t.statusCode == 0 {
		return http.StatusOK
	}
	return t.statusCode
}

func (t *ResponsesWriter) emitTerminal() error {
	eventType := "response.completed"
	status := "completed"
	if t.finishReason == chatFinishReasonLength {
		eventType = "response.incomplete"
		status = "incomplete"
	}
	env := t.responseEnvelope(status)
	if t.finishReason == chatFinishReasonLength {
		env["incomplete_details"] = map[string]any{"reason": "max_output_tokens"}
	}
	env["output"] = t.assembleOutput()
	jw := newJSONWriter()
	writeResponsesUsage(jw, t.UsageFacts())
	env["usage"] = json.RawMessage(jw.Bytes())

	return t.writeEvent(eventType, map[string]any{
		"response": env,
	})
}
