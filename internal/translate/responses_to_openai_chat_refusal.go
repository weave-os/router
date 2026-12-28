package translate

import (
	"strings"

	"weave-os/router/internal/sse"

	"github.com/tidwall/gjson"
)

func responsesMessageParts(item gjson.Result, kind responsesContentType, field string) string {
	var out strings.Builder
	for _, part := range item.Get("content").Array() {
		if responsesContentType(part.Get("type").String()) == kind {
			out.WriteString(part.Get(field).String())
		}
	}
	return out.String()
}

func responsesMessageText(item gjson.Result) string {
	return responsesMessageParts(item, responsesOutputText, "text")
}

func responsesMessageRefusal(item gjson.Result) string {
	return responsesMessageParts(item, responsesRefusal, "refusal")
}

func responsesResponseHasRefusal(resp gjson.Result) bool {
	for _, item := range resp.Get("output").Array() {
		if responsesItemType(item.Get("type").String()) == responsesMessageItem && responsesMessageRefusal(item) != "" {
			return true
		}
	}
	return false
}

func responsesResponseHasChatOutput(resp gjson.Result) bool {
	return responsesResponseHasUsableOutput(resp) || responsesResponseHasRefusal(resp)
}

func chatCompletionHasRefusal(body []byte) bool {
	return gjson.GetBytes(body, "choices.0.message.refusal").String() != ""
}

func (t *ResponsesToOpenAIChatWriter) emitMessageItem(oi int, item gjson.Result) error {
	if err := t.emitContentDelta(oi, responsesMessageText(item)); err != nil {
		return err
	}
	return t.emitRefusalDelta(oi, responsesMessageRefusal(item))
}

func (t *ResponsesToOpenAIChatWriter) emitRefusalDelta(oi int, text string) error {
	if text == "" {
		return nil
	}
	if err := t.lifecycle.Output(0); err != nil {
		return err
	}
	t.streamedItems[oi] = struct{}{}
	t.writeChunkHeader()
	t.bw.WriteString(`"choices":[{"index":0,"delta":{"refusal":`)
	sse.WriteJSONString(t.bw, text)
	t.bw.WriteString(`},"finish_reason":null}]}`)
	t.bw.WriteString("\n\n")
	return t.flushEvent()
}

func (t *ResponsesToOpenAIChatWriter) emitTerminalOutput(resp gjson.Result) error {
	for oi, item := range resp.Get("output").Array() {
		if _, streamed := t.streamedItems[oi]; streamed {
			continue
		}
		var err error
		switch responsesItemType(item.Get("type").String()) {
		case responsesMessageItem:
			err = t.emitMessageItem(oi, item)
		case responsesReasoningItem:
			err = t.emitReasoningDelta(oi, joinReasoningSummary(item.Get("summary")))
		case responsesFunctionCallItem, responsesCustomToolCallItem, responsesComputerCallItem:
		}
		if err != nil {
			return err
		}
	}
	return nil
}
