package translate

import (
	"strings"

	"github.com/tidwall/gjson"
)

func (t *ResponsesToAnthropicWriter) WithStopSequences(stops []string) *ResponsesToAnthropicWriter {
	t.stopSequences = normalizeStopSequences(stops)
	t.stopMatcher = newStopSequenceMatcher(t.stopSequences)
	return t
}

func (t *ResponsesToAnthropicWriter) handleTextDelta(data []byte) error {
	if t.matchedStopSequence != "" {
		return nil
	}
	oi := int(gjson.GetBytes(data, "output_index").Int())
	t.textDeltasSeen[oi] = true
	delta := gjson.GetBytes(data, "delta").String()
	if !t.stopMatcher.Active() {
		return t.emitResponsesTextDelta(oi, delta)
	}
	out, matched, hit := t.stopMatcher.Feed(delta)
	if hit {
		return t.completeResponsesTextOnStop(oi, out, matched)
	}
	if out == "" {
		return nil
	}
	return t.emitResponsesTextDelta(oi, out)
}

func (t *ResponsesToAnthropicWriter) emitResponsesTextDelta(oi int, delta string) error {
	idx, err := t.openBlock(oi, "text")
	if err != nil {
		return err
	}
	if err := t.lifecycle.Output(idx); err != nil {
		return err
	}
	return t.emitContentBlockDeltaText(idx, delta)
}

func (t *ResponsesToAnthropicWriter) completeResponsesTextOnStop(oi int, prefix, matched string) error {
	t.matchedStopSequence = matched
	if prefix != "" {
		if err := t.emitResponsesTextDelta(oi, prefix); err != nil {
			return err
		}
	}
	idx, open := t.itemBlocks[oi]
	if !open {
		return nil
	}
	delete(t.itemBlocks, oi)
	delete(t.itemKind, oi)
	return t.emitContentBlockStop(idx)
}

func (t *ResponsesToAnthropicWriter) handleOutputItemDone(data []byte) error {
	if t.matchedStopSequence != "" {
		return nil
	}
	oi := int(gjson.GetBytes(data, "output_index").Int())
	item := gjson.GetBytes(data, "item")
	if responsesItemType(item.Get("type").String()) == responsesFunctionCallItem {
		t.toolLedger.Close(oi, item.Get("call_id").String(), item.Get("name").String(), item.Get("arguments").String())
		return t.emitAcceptedTool(oi)
	}
	if item.Get("type").String() == "reasoning" {
		t.captureReasoningSignature(oi, item)
	}
	idx, ok := t.itemBlocks[oi]
	if !ok {
		return t.handleUnopenedItemDone(oi, item)
	}
	return t.closeOpenedItem(oi, idx)
}

func (t *ResponsesToAnthropicWriter) handleUnopenedItemDone(oi int, item gjson.Result) error {
	if !t.textDeltasSeen[oi] || !t.stopMatcher.Active() {
		return t.emitDoneOnlyItem(oi, item)
	}
	rem, matched, hit := t.stopMatcher.Flush()
	if hit {
		return t.completeResponsesTextOnStop(oi, rem, matched)
	}
	if rem == "" {
		return nil
	}
	if err := t.emitResponsesTextDelta(oi, rem); err != nil {
		return err
	}
	idx := t.itemBlocks[oi]
	delete(t.itemBlocks, oi)
	delete(t.itemKind, oi)
	return t.emitContentBlockStop(idx)
}

func (t *ResponsesToAnthropicWriter) closeOpenedItem(oi, idx int) error {
	switch t.itemKind[oi] {
	case "thinking":
		if err := t.emitReasoningSignatureDelta(oi, idx); err != nil {
			return err
		}
	case "text":
		if err := t.flushOpenTextItem(idx); err != nil {
			return err
		}
	}
	delete(t.itemBlocks, oi)
	delete(t.itemKind, oi)
	return t.emitContentBlockStop(idx)
}

func (t *ResponsesToAnthropicWriter) flushOpenTextItem(idx int) error {
	if !t.stopMatcher.Active() || t.matchedStopSequence != "" {
		return nil
	}
	rem, matched, hit := t.stopMatcher.Flush()
	if hit {
		t.matchedStopSequence = matched
	}
	if rem == "" {
		return nil
	}
	return t.emitContentBlockDeltaText(idx, rem)
}

func (t *ResponsesToAnthropicWriter) emitDoneOnlyMessage(item gjson.Result) error {
	var text strings.Builder
	item.Get("content").ForEach(func(_, part gjson.Result) bool {
		if part.Get("type").String() == "output_text" {
			text.WriteString(part.Get("text").String())
		}
		return true
	})
	out := text.String()
	if prefix, matched, ok := matchStopSequence(out, t.stopSequences); ok {
		t.matchedStopSequence = matched
		out = prefix
	}
	if out == "" {
		return nil
	}
	idx := t.blockIdx
	t.blockIdx++
	if err := t.lifecycle.Output(idx); err != nil {
		return err
	}
	if err := t.emitContentBlockStartText(idx); err != nil {
		return err
	}
	if err := t.emitContentBlockDeltaText(idx, out); err != nil {
		return err
	}
	return t.emitContentBlockStop(idx)
}

func (t *ResponsesToAnthropicWriter) handleTerminalResponsesEvent(data []byte, resp gjson.Result) error {
	if t.matchedStopSequence == "" {
		if !t.lifecycle.OutputStarted() && !t.hasPendingOutput() && responsesResponseHasUsableOutput(resp) {
			if err := t.emitTerminalOutput(resp); err != nil {
				return err
			}
		}
		if t.matchedStopSequence == "" {
			if err := t.settleTools(resp); err != nil {
				return err
			}
			if !t.lifecycle.OutputStarted() && !t.hasPendingOutput() {
				t.captureFinalResponse(data)
				return t.emitEmptyCompletion()
			}
		}
	}
	t.markOutputProgress()
	if err := t.lifecycle.Terminal(); err != nil {
		return err
	}
	t.captureFinalResponse(data)
	return nil
}

type responsesOutputSummary struct {
	matchedStop    string
	emittedToolUse bool
}

func writeResponsesOutputItems(jw *jsonWriter, output gjson.Result, accepted map[int]AcceptedToolCall, ledger *ToolCallLedger, reasoningScope string, stopSequences []string) responsesOutputSummary {
	var summary responsesOutputSummary
	pendingReasoningSignature := ""
	output.ForEach(func(index, item gjson.Result) bool {
		switch item.Get("type").String() {
		case "reasoning":
			sig := writeResponsesReasoningItem(jw, item, reasoningScope)
			if sig != "" {
				pendingReasoningSignature = sig
			}
		case "message":
			summary.matchedStop = writeResponsesMessageItem(jw, item, stopSequences)
		case "function_call":
			if writeResponsesFunctionCallItem(jw, int(index.Int()), accepted, ledger, &pendingReasoningSignature) {
				summary.emittedToolUse = true
			}
		}
		return summary.matchedStop == ""
	})
	return summary
}

func writeResponsesReasoningItem(jw *jsonWriter, item gjson.Result, reasoningScope string) string {
	text := joinReasoningSummary(item.Get("summary"))
	sig := encodeOpenAIReasoningSignature(item.Get("id").String(), item.Get("encrypted_content").String(), reasoningScope)
	if text == "" && sig == "" {
		return sig
	}
	jw.Obj()
	jw.Key("type")
	jw.Str("thinking")
	jw.Key("thinking")
	jw.Str(text)
	if sig != "" {
		jw.Key("signature")
		jw.Str(sig)
	}
	jw.EndObj()
	return sig
}

func writeResponsesMessageItem(jw *jsonWriter, item gjson.Result, stopSequences []string) string {
	matchedStop := ""
	item.Get("content").ForEach(func(_, part gjson.Result) bool {
		if part.Get("type").String() != "output_text" {
			return true
		}
		t := part.Get("text").String()
		if t == "" {
			return true
		}
		if prefix, stop, ok := matchStopSequence(t, stopSequences); ok {
			matchedStop = stop
			t = prefix
		}
		if t != "" {
			jw.Obj()
			jw.Key("type")
			jw.Str("text")
			jw.Key("text")
			jw.Str(t)
			jw.EndObj()
		}
		return matchedStop == ""
	})
	return matchedStop
}

func writeResponsesFunctionCallItem(jw *jsonWriter, index int, accepted map[int]AcceptedToolCall, ledger *ToolCallLedger, pendingSig *string) bool {
	call := accepted[index]
	if call.Suppression != ToolCallNotSuppressed {
		return false
	}
	jw.Obj()
	jw.Key("type")
	jw.Str("tool_use")
	jw.Key("id")
	id := ledger.ProjectID(index, sanitizeToolUseID)
	if *pendingSig != "" {
		id = embedOpenAIReasoningSignatureInID(id, *pendingSig)
		*pendingSig = ""
	}
	jw.Str(id)
	jw.Key("name")
	jw.Str(call.Name)
	jw.Key("input")
	jw.Raw(call.Arguments)
	jw.EndObj()
	return true
}
