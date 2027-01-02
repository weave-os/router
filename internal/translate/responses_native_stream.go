package translate

import (
	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/sse"
)

func (t *ResponsesWriter) PreserveNativeConversationCompletion() {
	t.preserveConversationCompletion = true
}

func (t *ResponsesWriter) validateNativeResponsesEvent(event jsonpath.Result) error {
	if !t.hasUpstreamOutput && nativeResponsesExplicitIncompleteFailure(event) {
		return nil
	}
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

func nativeResponsesEventHasUsableOutput(event jsonpath.Result) bool {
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
	_, payload := sse.ParseJSONEvent(event)
	if !jsonpath.ValidBytes(payload) {
		return nil
	}
	root := jsonpath.ParseBytes(payload)
	if id := root.Get("response.id").Str; id != "" {
		t.nativeResponseID = id
	}
	if sequence := root.Get("sequence_number"); sequence.Type == jsonpath.Number && (!t.nativeLastSequenceSet || sequence.Int() > t.nativeLastSequence) {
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

func (t *ResponsesWriter) ResetUncommitted() {
	if t.finalized {
		return
	}
	t.bw.Reset(t.inner)
	t.httpHeadersSent = false
	t.statusCode = 0
	t.streaming = false
	t.headersEmitted = false
	t.badgePrepended = false
	t.seq = 0
	t.outputIndexOffset = 0
	t.textItem = nil
	t.nativePreludeCreated = false
	t.nativeSequenceShift = 0
	t.nativeOutputIndexShift = 0
	t.nativeSyntheticBadgeEmitted = false
	t.nativeBadgeTargetSelected = false
	t.nativeBadgeDeltaPrepended = false
	t.nativeBadgeItemID = ""
	t.nativeBadgeOutputIndex = 0
	t.nativeBadgeHasOutputIndex = false
	t.nativeBadgeContentIndex = 0
	t.nativeBadgeHasContentIndex = false
	t.nativeNoticeItems = nil
	t.lifecycle = NewStreamLifecycle()
	t.toolLedger = NewToolCallLedger()
	t.ResetAttempt()
}
