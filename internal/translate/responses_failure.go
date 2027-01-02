package translate

import (
	"bytes"
	"net/http"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/sse"
)

const responsesContextOverflowCode = "context_length_exceeded"

func responsesErrorEventFailure(data []byte) (errType, msg string) {
	nested := jsonpath.GetBytes(data, "error")
	errType = nested.Get("code").String()
	if errType == "" {
		errType = nested.Get("type").String()
	}
	msg = nested.Get("message").String()
	if errType == "" {
		errType = jsonpath.GetBytes(data, "code").String()
	}
	if msg == "" {
		msg = jsonpath.GetBytes(data, "message").String()
	}
	return errType, msg
}

func responsesSSEFailure(b []byte) (errType, msg string, found bool) {
	rest := b
	for {
		event, n := splitBufferedResponsesEvent(rest)
		if n == 0 {
			return "", "", false
		}
		rest = rest[n:]
		_, data := sse.ParseJSONEvent(event)
		if len(data) == 0 || !jsonpath.ValidBytes(data) {
			continue
		}
		switch jsonpath.GetBytes(data, "type").String() {
		case "error":
			errType, msg = responsesErrorEventFailure(data)
			return errType, msg, true
		case "response.failed":
			errType, msg = responsesFailureFromResponse(jsonpath.GetBytes(data, "response"))
			return errType, msg, true
		case "response.incomplete":
			resp := jsonpath.GetBytes(data, "response")
			if responsesTerminalIsFailure(resp) {
				errType, msg = responsesFailureFromResponse(resp)
				return errType, msg, true
			}
		}
	}
}

func responsesFailureStatus(errType string) int {
	if errType == responsesContextOverflowCode {
		return http.StatusBadRequest
	}
	return http.StatusBadGateway
}

func bufferedContextOverflow(b []byte, body func(errType, msg string) []byte) error {
	errType, msg, found := responsesSSEFailure(b)
	if !found || responsesFailureStatus(errType) != http.StatusBadRequest {
		return nil
	}
	return &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: body(errType, msg)}
}

func splitBufferedResponsesEvent(buf []byte) (event []byte, n int) {
	if event, n = sse.SplitNext(buf); n != 0 {
		return event, n
	}
	if len(bytes.TrimSpace(buf)) == 0 {
		return nil, 0
	}
	return buf, len(buf)
}

func responsesTerminalIsFailure(resp jsonpath.Result) bool {
	if !resp.Exists() {
		return true
	}
	if resp.Get("status").String() == "failed" {
		return true
	}
	if err := resp.Get("error"); err.Exists() && err.Type != jsonpath.Null {
		return true
	}
	return resp.Get("status").String() == "incomplete" && resp.Get("incomplete_details.reason").String() != "max_output_tokens"
}

func openAIErrorBody(errType, msg string) []byte {
	if errType == "" {
		errType = "api_error"
	}
	if msg == "" {
		msg = "upstream Responses request failed"
	}
	jw := newJSONWriter()
	jw.Obj()
	jw.Key("error")
	jw.Obj()
	jw.Key("message")
	jw.Str(msg)
	jw.Key("type")
	jw.Str(errType)
	jw.EndObj()
	jw.EndObj()
	return jw.Bytes()
}

func (t *ResponsesWriter) FinalizeNativeFailure(code, message string, beforeStream func(http.ResponseWriter)) error {
	if t.finalized || t.completedEmitted {
		return nil
	}
	if t.nativeStreamStarted || t.nativePreludeCreated {
		t.failureCode, t.failureMessage = code, message
		return t.FinalizeError(nil)
	}
	if notices, ok := t.inner.(*NoticeDelivery); ok {
		if finished, err := notices.finalizeResponsesFailure(code, message); finished {
			return err
		}
	}
	sink := t.beforeNotices
	if sink == nil {
		sink = t.inner
	}
	beforeStream(sink)
	return nil
}

func (t *ResponsesWriter) WrapInnerForNotices(wrap func(http.ResponseWriter) http.ResponseWriter) {
	t.beforeNotices = t.inner
	t.WrapInner(wrap)
}

func (t *ResponsesWriter) SetUpstreamFailureMessage(message string) {
	if t.failureCode == "" && message != "" {
		t.failureCode, t.failureMessage = "upstream_error", message
	}
}

func (d *NoticeDelivery) finalizeResponsesFailure(code, message string) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	sink, ok := d.sink.(*protocolNoticeSink)
	if !ok || sink.responses == nil || !sink.streaming || !sink.emitted {
		return false, nil
	}
	w := sink.responses
	w.failureCode, w.failureMessage = code, message
	return true, w.FinalizeError(nil)
}
