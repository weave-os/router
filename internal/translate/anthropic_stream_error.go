package translate

import (
	"fmt"
	"net/http"

	"weave-os/router/internal/providers"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const openAIChatStreamFailureMessage = "upstream stream reported an error"

func anthropicErrorTypeForStatus(status int) string {
	switch {
	case status == http.StatusTooManyRequests:
		return "rate_limit_error"
	case status == http.StatusServiceUnavailable:
		return "overloaded_error"
	case status >= 500:
		return "api_error"
	case status == http.StatusBadRequest:
		return "invalid_request_error"
	default:
		return "api_error"
	}
}

func upstreamErrorMessage(body string, status int) string {
	if body != "" {
		if m := gjson.Get(body, "error.message"); m.Exists() && m.String() != "" {
			return m.String()
		}
		if m := gjson.Get(body, "message"); m.Exists() && m.String() != "" {
			return m.String()
		}
	}
	return fmt.Sprintf("upstream provider returned HTTP %d", status)
}

func (t *AnthropicSSETranslator) failOnOpenAIStreamError(data []byte) error {
	failure := openAIChatStreamFailure(data)
	if failure == nil {
		return nil
	}
	t.extractAndForwardUsage(data)
	if t.lifecycle.State() == StreamStarted {
		if err := t.lifecycle.Fail(); err != nil {
			return err
		}
	}
	t.closed = true
	return failure
}

func openAIChatStreamFailure(data []byte) *providers.UpstreamErrorResponse {
	upstream := gjson.GetBytes(data, "error")
	declared := upstream.Exists() && upstream.Type != gjson.Null
	if !declared && gjson.GetBytes(data, "choices.0.finish_reason").Str != "error" {
		return nil
	}
	status := responsesFailureStatus(upstream.Get("code").String())
	if code := upstream.Get("code").Int(); code >= 400 && code <= 599 {
		status = int(code)
	}
	return &providers.UpstreamErrorResponse{
		Status: status,
		Body:   openAIChatStreamFailureBody(upstream, status),
		Cause:  ErrStreamIncomplete,
	}
}

func openAIChatStreamFailureBody(upstream gjson.Result, status int) []byte {
	errType := anthropicErrorTypeForStatus(status)
	if upstream.Get("message").Str != "" && len(upstream.Raw) <= upstreamErrorBodyCap {
		body := append(append([]byte(`{"error":`), upstream.Raw...), '}')
		if typed, err := sjson.SetBytes(body, "error.type", errType); err == nil {
			return typed
		}
	}
	msg := upstream.Str
	if msg == "" || len(msg) > upstreamErrorBodyCap {
		msg = openAIChatStreamFailureMessage
	}
	return openAIErrorBody(errType, msg)
}
