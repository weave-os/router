package translate

import (
	"bytes"
	"errors"
	"net/http"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/sse"
)

const responsesContextOverflowCode = "context_length_exceeded"

var ErrResponsesContentFiltered = errors.New("upstream Responses result was content filtered")

func nativeResponsesIncompleteFailure(resp jsonpath.Result) bool {
	return resp.Get("status").Str == "incomplete" && responsesTerminalIsFailure(resp)
}

func nativeResponsesExplicitIncompleteFailure(event jsonpath.Result) bool {
	if responsesEventType(event.Get("type").Str) != responsesIncomplete {
		return false
	}
	resp := event.Get("response")
	return nativeResponsesIncompleteFailure(resp) &&
		(resp.Get("incomplete_details.reason").Str != "" || resp.Get("error").IsObject())
}

func NativeResponsesIncompleteError(payload []byte) error {
	resp := jsonpath.GetBytes(payload, "response")
	if !nativeResponsesIncompleteFailure(resp) {
		return nil
	}
	if resp.Get("incomplete_details.reason").Str == "content_filter" && resp.Get("error").Type == jsonpath.Null {
		return &providers.UpstreamStatusError{Status: http.StatusUnprocessableEntity, Cause: ErrResponsesContentFiltered}
	}
	code, _ := responsesFailureFromResponse(resp)
	return &providers.UpstreamStatusError{Status: responsesFailureStatus(code)}
}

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
