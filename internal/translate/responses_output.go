package translate

import (
	"sort"
	"strings"
)

func (t *ResponsesWriter) completesAtDone(done bool) bool {
	if !done || t.finishReason != "" {
		return done
	}
	for _, entry := range t.toolLedger.Entries() {
		item, exists := t.toolItems[entry.SourceIndex]
		if exists && !item.closed && !item.mapping.Custom && entry.Accept(nil).Issue != nil {
			return false
		}
	}
	return true
}

func (t *ResponsesWriter) acceptLedgerCalls() {
	for _, entry := range t.toolLedger.Entries() {
		var call AcceptedToolCall
		if mapping, mapped := t.toolMappings[entry.Name]; mapped && mapping.Custom {
			call = entry.acceptRaw()
		} else {
			call = entry.Accept(nil)
		}
		if item, exists := t.toolItems[entry.SourceIndex]; exists {
			arrivedWhole := call.Issue == nil && entry.Arguments.Len() > 0 && !item.mapping.Custom
			cutOffByFailedStream := !arrivedWhole && !item.closed && t.finishReason == "" && t.lifecycle.State() == StreamFailed
			if cutOffByFailedStream {
				delete(t.toolItems, entry.SourceIndex)
				continue
			}
			item.call = call
			t.sawToolCall = true
		}
	}
}

type indexedOutputItem struct {
	outputIndex int
	item        map[string]any
}

func (t *ResponsesWriter) closeActiveTextItem(appendFooter bool) error {
	item := t.activeTextItem
	if item == nil {
		return nil
	}
	if appendFooter && t.footerText != "" && !t.sawToolCall && t.finishReason == "stop" && !feedbackFooterPattern.MatchString(item.text.String()) && !strings.HasSuffix(item.text.String(), t.footerText) {
		item.text.WriteString(t.footerText)
		if err := t.emitTextDelta(item, t.footerText); err != nil {
			return err
		}
	}
	if err := t.emitTextDone(item); err != nil && len(t.toolMappings) > 0 {
		return err
	}
	if err := t.emitContentPartDone(item); err != nil && len(t.toolMappings) > 0 {
		return err
	}
	if err := t.emitMessageItemDone(item); err != nil && len(t.toolMappings) > 0 {
		return err
	}
	t.activeTextItem = nil
	return nil
}

func (t *ResponsesWriter) assembleOutput() []any {
	items := make([]indexedOutputItem, 0, len(t.toolItems)+len(t.reasoningItems)+len(t.textItems))
	for _, reasoning := range t.reasoningItems {
		if reasoning.encryptedContent != "" {
			items = append(items, indexedOutputItem{reasoning.outputIndex, geminiSignatureCarrierOutputItem(reasoning.itemID, reasoning.encryptedContent)})
			continue
		}
		items = append(items, indexedOutputItem{reasoning.outputIndex, reasoningOutputItem(reasoning.itemID, reasoning.text)})
	}
	for _, textItem := range t.textItems {
		items = append(items, indexedOutputItem{textItem.outputIndex, map[string]any{
			"id":     textItem.itemID,
			"type":   "message",
			"status": "completed",
			"role":   "assistant",
			"content": []any{map[string]any{
				"type":        "output_text",
				"text":        textItem.text.String(),
				"annotations": []any{},
			}},
		}})
	}
	for _, item := range t.toolItems {
		if len(t.toolMappings) > 0 && !item.opened {
			continue
		}
		if item.mapping.Custom {
			input, err := customToolInput(item.call.Arguments)
			if err != nil {
				continue
			}
			call := map[string]any{
				"id":      item.itemID,
				"type":    "custom_tool_call",
				"status":  "completed",
				"call_id": item.callID,
				"name":    item.name,
				"input":   input,
			}
			if item.mapping.Namespace != "" {
				call["namespace"] = item.mapping.Namespace
			}
			items = append(items, indexedOutputItem{item.outputIndex, call})
			continue
		}
		call := map[string]any{
			"id":                      item.itemID,
			"type":                    "function_call",
			"status":                  "completed",
			"call_id":                 item.callID,
			"name":                    item.name,
			"arguments":               item.call.Arguments,
			"encrypted_function_args": []string{},
		}
		if item.mapping.Namespace != "" {
			call["namespace"] = item.mapping.Namespace
		}
		items = append(items, indexedOutputItem{item.outputIndex, call})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].outputIndex < items[j].outputIndex })
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item.item)
	}
	return out
}
