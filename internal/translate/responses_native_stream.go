package translate

import (
	"weave-os/router/internal/sse"

	"github.com/tidwall/gjson"
)

func (t *ResponsesWriter) PreserveNativeConversationCompletion() {
	t.preserveConversationCompletion = true
}

func (t *ResponsesWriter) validateNativeResponsesEvent(event gjson.Result) error {
	if nativeResponsesEventHasUsableOutput(event) {
		t.hasUpstreamOutput = true
	}
	switch eventType := responsesEventType(event.Get("type").Str); eventType {
	case responsesCompleted, responsesIncomplete:
		resp := event.Get("response")
		status := resp.Get("status")
		if t.preserveConversationCompletion && eventType == responsesCompleted &&
			(!status.Exists() || nativeResponsesStatus(status.Str) == nativeResponsesStatusCompleted) {
			return nil
		}
		if !t.hasUpstreamOutput && nativeResponsesIsEmptyTerminal(resp) {
			t.nativeEmptyRejected = true
			return emptyCompletionOpenAIError()
		}
	default:
	}
	return nil
}

func nativeResponsesEventHasUsableOutput(event gjson.Result) bool {
	switch responsesEventType(event.Get("type").Str) {
	case responsesOutputTextDelta, responsesRefusalDelta, responsesReasoningSummaryDelta:
		return event.Get("delta").Str != ""
	case responsesOutputTextDone, responsesReasoningSummaryDone:
		return event.Get("text").Str != ""
	case responsesRefusalDone:
		return event.Get("refusal").Str != ""
	case responsesContentPartAdded, responsesContentPartDone:
		return nativeResponsesContentHasUsableOutput(event.Get("part"))
	case responsesReasoningSummaryPartAdded, responsesReasoningSummaryPartDone:
		return event.Get("part.text").Str != ""
	case responsesOutputItemAdded, responsesOutputItemDone:
		return nativeResponsesItemHasUsableOutput(event.Get("item"))
	default:
	}
	return false
}

func (t *ResponsesWriter) writeNativeResponsesFrame(event, delimiter []byte) error {
	if _, err := t.bw.Write(event); err != nil {
		return err
	}
	if _, err := t.bw.Write(delimiter); err != nil {
		return err
	}
	t.nativeStreamStarted = true
	_, payload := sse.ParseEvent(event)
	if !gjson.ValidBytes(payload) {
		return nil
	}
	root := gjson.ParseBytes(payload)
	if id := root.Get("response.id").Str; id != "" {
		t.nativeResponseID = id
	}
	if sequence := root.Get("sequence_number"); sequence.Type == gjson.Number && (!t.nativeLastSequenceSet || sequence.Int() > t.nativeLastSequence) {
		t.nativeLastSequence = sequence.Int()
		t.nativeLastSequenceSet = true
	}
	switch responsesEventType(root.Get("type").Str) {
	case responsesCompleted, responsesIncomplete, responsesFailed:
		t.completedEmitted = true
	default:
	}
	return nil
}

func (t *ResponsesWriter) shouldHoldNativeEvent(eventType responsesEventType, itemType responsesItemType) bool {
	if t.footerText == "" || t.sawToolCall {
		return false
	}
	switch eventType {
	case responsesOutputTextDone, responsesContentPartDone:
		return true
	case responsesOutputItemDone:
		return itemType == responsesMessageItem || itemType == ""
	default:
	}
	return false
}

func (t *ResponsesWriter) processFinalPassthroughSSETail() error {
	if t.buf.Len() > 0 {
		event := append([]byte(nil), t.buf.Bytes()...)
		t.buf.Reset()
		t.nativeStreamScanner.Reset()
		if err := t.writeNativeResponsesEvent(event, nil); err != nil {
			return err
		}
	} else {
		t.nativeStreamScanner.Reset()
	}
	return t.flushNativeHeldEvents(t.footerText != "" && !t.sawToolCall)
}
