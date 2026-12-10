package translate

import "github.com/tidwall/gjson"

func (t *ResponsesToOpenAIChatWriter) emitTerminalOutput(resp gjson.Result) error {
	started := t.lifecycle.OutputStarted()
	for index, item := range resp.Get("output").Array() {
		switch responsesItemType(item.Get("type").String()) {
		case responsesMessageItem:
			if err := t.textProgress.reconcileItem(index, item, t.emitContentDelta); err != nil {
				return err
			}
		case responsesReasoningItem:
			if _, emitted := t.reasoningItems[index]; !emitted && !started {
				if err := t.emitReasoningDelta(index, joinReasoningSummary(item.Get("summary"))); err != nil {
					return err
				}
			}
		case responsesFunctionCallItem, responsesCustomToolCallItem, responsesComputerCallItem:
		}
	}
	return nil
}

func (t *ResponsesToAnthropicWriter) handleTerminalEvent(data []byte) error {
	resp := gjson.GetBytes(data, "response")
	if responsesTerminalIsFailure(resp) {
		errType, msg := responsesFailureFromResponse(resp)
		return t.emitStreamErrorEvent(errType, msg)
	}
	t.captureFinalResponse(data)
	if !t.lifecycle.OutputStarted() && !t.hasPendingOutput() && responsesResponseHasUsableOutput(resp) {
		if err := t.emitTerminalOutput(resp); err != nil {
			return err
		}
	} else if err := t.reconcileTerminalText(resp); err != nil {
		return err
	}
	if err := t.settleTools(resp); err != nil {
		return err
	}
	if !t.lifecycle.OutputStarted() && !t.hasPendingOutput() {
		return t.emitEmptyCompletion()
	}
	t.markOutputProgress()
	return t.lifecycle.Terminal()
}

func (t *ResponsesToAnthropicWriter) reconcileTerminalText(resp gjson.Result) error {
	items := resp.Get("output").Array()
	for index := range t.itemBlocks {
		if index >= 0 && index < len(items) && t.itemKind[index] == "thinking" {
			t.captureReasoningSignature(index, items[index])
		}
	}
	for index, item := range items {
		if responsesItemType(item.Get("type").String()) != responsesMessageItem {
			continue
		}
		if err := t.textProgress.reconcileItem(index, item, func(pos responsesTextPosition, text string) error {
			return t.emitTerminalTextDelta(pos, text, items)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (t *ResponsesToAnthropicWriter) emitTerminalTextDelta(pos responsesTextPosition, text string, items []gjson.Result) error {
	if _, exists := t.itemBlocks[pos.item]; !exists && len(t.itemBlocks) > 0 {
		if err := t.settleOpenTools(items); err != nil {
			return err
		}
		if err := t.closeOpenBlocks(); err != nil {
			return err
		}
	}
	return t.emitMessageText(pos, text)
}

func (t *ResponsesToAnthropicWriter) settleOpenTools(items []gjson.Result) error {
	for _, entry := range t.toolLedger.Entries() {
		index := entry.SourceIndex
		if t.itemKind[index] != "tool_use" {
			continue
		}
		if index >= 0 && index < len(items) && responsesItemType(items[index].Get("type").String()) == responsesFunctionCallItem {
			item := items[index]
			t.toolLedger.Close(index, item.Get("call_id").String(), item.Get("name").String(), item.Get("arguments").String())
		}
		if err := t.emitAcceptedTool(index); err != nil {
			return err
		}
	}
	return nil
}
