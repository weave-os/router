package translate

import (
	"fmt"
	"strings"

	"weave-os/router/internal/jsonpath"
)

const routerReasoningItemIDPrefix = "rs_router"

type responsesSummaryItem struct {
	itemID           string
	outputIndex      int
	text             string
	encryptedContent string
}

func chatDeltaReasoning(delta jsonpath.Result) string {
	if reasoning := delta.Get("reasoning_content").Str; reasoning != "" {
		return reasoning
	}
	return delta.Get("reasoning").Str
}

func (t *ResponsesWriter) flushReasoning() error {
	if t.pendingReasoning.Len() == 0 {
		return nil
	}
	item := &responsesSummaryItem{itemID: newResponsesID(routerReasoningItemIDPrefix), text: t.pendingReasoning.String()}
	t.pendingReasoning.Reset()
	t.reasoningItems = append(t.reasoningItems, item)
	item.outputIndex = t.nextOutputIndex()
	if err := t.lifecycle.Output(item.outputIndex); err != nil {
		return err
	}
	if err := t.writeEvent("response.output_item.added", map[string]any{
		"output_index": item.outputIndex,
		"item":         map[string]any{"id": item.itemID, "type": "reasoning", "summary": []any{}},
	}); err != nil {
		return err
	}
	return t.writeReasoningSummary(item)
}

func (t *ResponsesWriter) writeReasoningSummary(item *responsesSummaryItem) error {
	envelope := func() map[string]any {
		return map[string]any{"item_id": item.itemID, "output_index": item.outputIndex, "summary_index": 0}
	}
	events := []struct {
		eventType    string
		payloadField string
		value        any
	}{
		{"response.reasoning_summary_part.added", "part", map[string]any{"type": "summary_text", "text": ""}},
		{"response.reasoning_summary_text.delta", "delta", item.text},
		{"response.reasoning_summary_text.done", "text", item.text},
		{"response.reasoning_summary_part.done", "part", map[string]any{"type": "summary_text", "text": item.text}},
	}
	for _, event := range events {
		payload := envelope()
		payload[event.payloadField] = event.value
		if err := t.writeEvent(event.eventType, payload); err != nil {
			return err
		}
	}
	return t.writeEvent("response.output_item.done", map[string]any{
		"output_index": item.outputIndex,
		"item":         reasoningOutputItem(item.itemID, item.text),
	})
}

func reasoningOutputItem(itemID, text string) map[string]any {
	return map[string]any{
		"id":      itemID,
		"type":    "reasoning",
		"summary": []any{map[string]any{"type": "summary_text", "text": text}},
	}
}

func isRouterReasoningItem(item jsonpath.Result) bool {
	if item.Get("type").Str != "reasoning" || !strings.HasPrefix(item.Get("id").Str, routerReasoningItemIDPrefix+"_") {
		return false
	}
	if encrypted := item.Get("encrypted_content"); encrypted.Type == jsonpath.String && encrypted.Str != "" {
		return false
	}
	content := item.Get("content")
	return content.Type == jsonpath.Null || (content.IsArray() && len(content.Array()) == 0)
}

func isRouterOwnedReasoning(item jsonpath.Result) bool {
	_, _, isSignatureCarrier := parseGeminiSignatureCarrier(item)
	return isSignatureCarrier || isRouterReasoningItem(item)
}

func StripRouterReasoningFromResponsesInput(body []byte) ([]byte, error) {
	if !bodyMayContainRouterReasoning(body) {
		return body, nil
	}
	input := jsonpath.GetBytes(body, "input")
	if !input.IsArray() {
		return stripLoneRouterReasoningInput(body, input)
	}
	remover := responsesItemRemover{rw: bodySpanRewriter{body: body}}
	input.ForEach(func(_, item jsonpath.Result) bool {
		if isRouterOwnedReasoning(item) {
			remover.remove(item)
		} else {
			remover.keep(item)
		}
		return true
	})
	return remover.finish(), nil
}

func stripLoneRouterReasoningInput(body []byte, input jsonpath.Result) ([]byte, error) {
	if !isRouterOwnedReasoning(input) {
		return body, nil
	}
	stripped, err := jsonpath.DeleteBytes(body, "input.0")
	if err != nil {
		return nil, fmt.Errorf("strip router reasoning from lone Responses input: %w", err)
	}
	return stripped, nil
}

func (r *ResponsesConversion) addReasoningInput(item jsonpath.Result, path string) {
	if _, _, isSignatureCarrier := parseGeminiSignatureCarrier(item); isSignatureCarrier {
		r.Report = append(r.Report, ResponseTransform{Code: "responses_gemini_signature_restored", Action: "dropped", Path: path})
		return
	}
	if isRouterReasoningItem(item) {
		r.Report = append(r.Report, ResponseTransform{Code: "responses_router_reasoning_dropped", Action: "dropped", Path: path})
		return
	}
	r.Requirements.ReasoningReplay = true
	r.Requirements.NativeOnly = true
	r.Report = append(r.Report, ResponseTransform{Code: "responses_reasoning_native_only", Action: "preserved", Path: path})
}

func (c *portableCodexResponsesConverter) convertReasoning(item jsonpath.Result, path string) {
	if _, _, isSignatureCarrier := parseGeminiSignatureCarrier(item); isSignatureCarrier {
		c.report("responses_gemini_signature_restored", "dropped", path)
		return
	}
	if isRouterReasoningItem(item) {
		c.report("responses_router_reasoning_dropped", "dropped", path)
		return
	}
	summary := item.Get("summary")
	if summary.Exists() && !summary.IsArray() {
		c.result.Requirements.ReasoningReplay = true
		c.markNativeOnly("responses_reasoning_summary_native_only", path+".summary")
		return
	}
	content := item.Get("content")
	if content.Type != jsonpath.Null && (!content.IsArray() || len(content.Array()) > 0) {
		c.result.Requirements.ReasoningReplay = true
		c.markNativeOnly("responses_reasoning_content_native_only", path+".content")
		return
	}
	unknown := false
	item.ForEach(func(key, _ jsonpath.Result) bool {
		switch key.Str {
		case "type", "id", "summary", "content", "encrypted_content", "status", "internal_chat_message_metadata_passthrough":
		default:
			unknown = true
		}
		return true
	})
	if unknown {
		c.result.Requirements.ReasoningReplay = true
		c.markNativeOnly("responses_reasoning_unknown_native_only", path)
		return
	}
	if encrypted := item.Get("encrypted_content"); encrypted.Type != jsonpath.String || encrypted.Str == "" {
		c.result.Requirements.ReasoningReplay = true
		c.markNativeOnly("responses_reasoning_replay_native_only", path)
		return
	}
	c.report("responses_encrypted_reasoning_dropped", "dropped", path)
}
