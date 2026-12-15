package translate

import (
	"encoding/json"
	"errors"
	"net/http"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/usage"
)

func applyResponsesCompletionStatus(env map[string]any, finishReason string, hasToolCalls bool) string {
	var reason string
	switch finishReason {
	case string(chatFinishFiltered):
		reason = string(chatFinishFiltered)
	case string(chatFinishLength):
		if !hasToolCalls {
			reason = "max_output_tokens"
		}
	}
	if reason == "" {
		env["status"] = "completed"
		return "response.completed"
	}
	env["status"] = "incomplete"
	env["incomplete_details"] = map[string]any{"reason": reason}
	return "response.incomplete"
}

func shouldAppendResponsesChatFooter(footer, text, finishReason string, hasToolCalls bool) bool {
	if footer == "" || hasToolCalls || finishReason != "stop" {
		return false
	}
	return !feedbackFooterPattern.MatchString(text)
}

func responsesHasOutputOrCap(hasOutput bool, finishReason string) bool {
	return hasOutput || finishReason == string(chatFinishLength)
}

func (t *ResponsesWriter) emitTerminalCompleted() error {
	if t.completedEmitted {
		return nil
	}
	if err := t.lifecycle.Terminal(); err != nil {
		return err
	}
	t.completedEmitted = true
	return t.emitCompleted()
}

func (t *ResponsesWriter) completeAtDone() error {
	if err := t.closeOpenItems(); err != nil {
		return err
	}
	if !responsesHasOutputOrCap(t.lifecycle.OutputStarted(), t.finishReason) {
		return nil
	}
	return t.emitTerminalCompleted()
}

func (t *ResponsesWriter) finishChatChunk(finishReason string) error {
	t.finishReason = finishReason
	if !responsesHasOutputOrCap(t.hasUpstreamOutput, t.finishReason) {
		if len(t.toolMappings) > 0 && len(t.toolItems) > 0 {
			if err := t.closeOpenItems(); err != nil {
				return err
			}
		}
		return emptyCompletionOpenAIError()
	}
	if err := t.ensureBadgeItem(); err != nil {
		return err
	}
	if err := t.closeOpenItems(); err != nil {
		return err
	}
	if !t.UsageFacts().Present {
		return nil
	}
	return t.emitTerminalCompleted()
}

func (t *ResponsesWriter) emitCompleted() error {
	env := t.responseEnvelope("completed")
	eventType := applyResponsesCompletionStatus(env, t.finishReason, t.sawToolCall)
	env["output"] = t.assembleOutput()
	jw := newJSONWriter()
	writeResponsesUsage(jw, t.UsageFacts())
	env["usage"] = json.RawMessage(jw.Bytes())

	return t.writeEvent(eventType, map[string]any{
		"response": env,
	})
}

type bufferedChatCompletion struct {
	root     jsonpath.Result
	parseErr error
	emptyErr error
}

func classifyBufferedChatCompletion(body []byte) *bufferedChatCompletion {
	if !jsonpath.ValidBytes(body) {
		return &bufferedChatCompletion{parseErr: errors.New("invalid JSON")}
	}
	completion := &bufferedChatCompletion{root: jsonpath.ParseBytes(body)}
	choice := completion.root.Get("choices.0")
	hasOutput := chatMessageHasUsableOutput(choice.Get("message"))
	if !responsesHasOutputOrCap(hasOutput, choice.Get("finish_reason").Str) {
		completion.emptyErr = emptyCompletionOpenAIError()
	}
	return completion
}

func (t *ResponsesWriter) bufferedTranslatedCompletion() *bufferedChatCompletion {
	if t.passthrough || t.streaming || t.statusCode >= http.StatusBadRequest {
		return nil
	}
	if t.completion == nil {
		t.completion = classifyBufferedChatCompletion(t.buf.Bytes())
	}
	return t.completion
}

func (t *ResponsesWriter) ValidateBufferedTranslatedCompletion() error {
	if completion := t.bufferedTranslatedCompletion(); completion != nil {
		return completion.emptyErr
	}
	return nil
}

func (t *ResponsesWriter) finalizeBufferedTranslatedCompletion() error {
	body := t.buf.Bytes()
	completion := t.bufferedTranslatedCompletion()
	if completion == nil {
		t.inner.Header().Set("Content-Type", "application/json")
		t.inner.WriteHeader(t.statusCode)
		_, err := t.inner.Write(body)
		return err
	}

	t.observeUsage(jsonpath.GetBytes(body, "usage"), usage.ParseOpenAI, nil)
	translated, err := completion.toResponse(t.responseID, t.model, t.createdAt, t.toolMappings, t.computeBadgeText(), t.footerText, t.UsageFacts())
	if err != nil {
		t.inner.Header().Set("Content-Type", "application/json")
		t.inner.WriteHeader(http.StatusBadGateway)
		_, _ = t.inner.Write([]byte(`{"error":{"message":"translation failed","type":"api_error"}}`))
		return err
	}
	if completion.emptyErr != nil {
		return completion.emptyErr
	}
	t.inner.Header().Set("Content-Type", "application/json")
	if t.statusCode != 0 {
		t.inner.WriteHeader(t.statusCode)
	}
	_, err = t.inner.Write(translated)
	return err
}

func (c *bufferedChatCompletion) toResponse(responseID, model string, createdAt int64, mappings map[string]ResponsesToolMapping, badge, footer string, facts usage.Facts) ([]byte, error) {
	if c.parseErr != nil {
		return nil, c.parseErr
	}
	root := c.root
	if model == "" {
		model = root.Get("model").Str
	}

	finishReason := root.Get("choices.0.finish_reason").Str
	out := map[string]any{
		"id":         responseID,
		"object":     "response",
		"created_at": createdAt,
		"model":      model,
	}

	choice := root.Get("choices.0.message")
	output := []any{}
	if reasoning := chatDeltaReasoning(choice); reasoning != "" {
		output = append(output, reasoningOutputItem(newResponsesID(routerReasoningItemIDPrefix), reasoning))
	}
	text := badge
	text += chatContentText(choice.Get("content"))
	calls, _ := acceptedChatToolCallsWithMappings(choice.Get("tool_calls"), nil, false, mappings)
	applyResponsesCompletionStatus(out, finishReason, len(calls) > 0)
	if shouldAppendResponsesChatFooter(footer, text, finishReason, len(calls) > 0) {
		text += footer
	}
	if text != "" {
		output = append(output, map[string]any{
			"id":     newResponsesID("msg"),
			"type":   "message",
			"status": "completed",
			"role":   "assistant",
			"content": []any{map[string]any{
				"type":        "output_text",
				"text":        text,
				"annotations": []any{},
			}},
		})
	}
	wireIDs := NewToolCallLedger()
	for index, call := range calls {
		wireIDs.Upsert(index, call.ID, call.Name)
		alias := call.Name
		mapping, mapped := mappings[alias]
		if !mapped {
			mapping = ResponsesToolMapping{Name: alias}
		}
		callID := wireIDs.ProjectID(index, clampOpenAIToolCallID)
		if _, signature := extractSignatureFromID(call.ID); signature != "" {
			output = append(output, geminiSignatureCarrierOutputItem(newResponsesID(geminiSignatureCarrierIDPrefix), geminiSignatureCarrierContent(callID, signature)))
		}
		item := map[string]any{
			"id":      newResponsesID(toolCallItemIDPrefix(mapping.Custom)),
			"status":  "completed",
			"call_id": callID,
			"name":    mapping.Name,
		}
		if mapping.Namespace != "" {
			item["namespace"] = mapping.Namespace
		}
		if mapping.Custom {
			input, err := truncationAwareCustomToolInput(call.Arguments, finishReason)
			if err != nil {
				return nil, err
			}
			item["type"] = "custom_tool_call"
			item["input"] = input
		} else {
			item["type"] = "function_call"
			item["arguments"] = call.Arguments
			item["encrypted_function_args"] = []string{}
		}
		output = append(output, item)
	}
	out["output"] = output

	jw := newJSONWriter()
	writeResponsesUsage(jw, facts)
	out["usage"] = json.RawMessage(jw.Bytes())

	return json.Marshal(out)
}
