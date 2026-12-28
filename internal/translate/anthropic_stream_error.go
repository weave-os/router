package translate

import (
	"fmt"
	"net/http"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/providers"
)

const openAIChatStreamFailureMessage = "upstream stream reported an error"

var openAIStreamErrorStatuses = map[string]int{
	responsesContextOverflowCode:                      http.StatusBadRequest,
	"rate_limit_exceeded":                             http.StatusTooManyRequests,
	"insufficient_quota":                              http.StatusTooManyRequests,
	string(providers.ProviderErrorTypeInvalidRequest): http.StatusBadRequest,
	string(providers.ProviderErrorTypeAuthentication): http.StatusUnauthorized,
	string(providers.ProviderErrorTypePermission):     http.StatusForbidden,
	string(providers.ProviderErrorTypeNotFound):       http.StatusNotFound,
	string(providers.ProviderErrorTypeRateLimit):      http.StatusTooManyRequests,
}

func anthropicErrorTypeForStatus(status int) string {
	switch {
	case status == http.StatusTooManyRequests:
		return "rate_limit_error"
	case status == http.StatusServiceUnavailable:
		return "overloaded_error"
	case status >= 400 && status < 500:
		return "invalid_request_error"
	default:
		return "api_error"
	}
}

func upstreamErrorMessage(body string, status int) string {
	if body != "" {
		if m := jsonpath.Get(body, "error.message"); m.Exists() && m.String() != "" {
			return m.String()
		}
		if m := jsonpath.Get(body, "message"); m.Exists() && m.String() != "" {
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
	upstream := jsonpath.GetBytes(data, "error")
	declared := upstream.Exists() && upstream.Type != jsonpath.Null
	if !declared && jsonpath.GetBytes(data, "choices.0.finish_reason").Str != "error" {
		return nil
	}
	status := openAIStreamErrorStatus(upstream)
	return &providers.UpstreamErrorResponse{
		Status: status,
		Body:   openAIChatStreamFailureBody(upstream, status),
		Cause:  ErrStreamIncomplete,
	}
}

func openAIStreamErrorStatus(upstream jsonpath.Result) int {
	code := upstream.Get("code")
	if n := code.Int(); n >= 400 && n <= 599 {
		return int(n)
	}
	if status, ok := openAIStreamErrorStatuses[code.String()]; ok {
		return status
	}
	if status, ok := openAIStreamErrorStatuses[upstream.Get("type").String()]; ok {
		return status
	}
	return http.StatusBadGateway
}

func openAIChatStreamFailureBody(upstream jsonpath.Result, status int) []byte {
	errType := anthropicErrorTypeForStatus(status)
	if upstream.Get("message").Str != "" && len(upstream.Raw) <= upstreamErrorBodyCap {
		body := append(append([]byte(`{"error":`), upstream.Raw...), '}')
		if typed, err := jsonpath.SetBytes(body, "error.type", errType); err == nil {
			return typed
		}
	}
	msg := upstream.Str
	if msg == "" || len(msg) > upstreamErrorBodyCap {
		msg = openAIChatStreamFailureMessage
	}
	return openAIErrorBody(errType, msg)
}
