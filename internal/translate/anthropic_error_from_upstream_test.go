package translate_test

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/translate"
)

func anthropicErrObj(t *testing.T, out []byte) map[string]any {
	t.Helper()
	doc := unmarshal(t, out)
	require.Equal(t, "error", doc["type"])
	errObj, _ := doc["error"].(map[string]any)
	require.NotNil(t, errObj)
	return errObj
}

// A Gemini upstream error carries no error.type; its type is a Google RPC
// error.status. Passing it through mapped to an empty Anthropic error type, so
// the client saw {"type":"error","error":{"type":""}}.
func TestOpenAIToAnthropicError_MapsGeminiRPCStatus(t *testing.T) {
	body := []byte(`{"error":{"code":429,"message":"Resource has been exhausted","status":"RESOURCE_EXHAUSTED"}}`)
	errObj := anthropicErrObj(t, translate.OpenAIToAnthropicError(body))
	assert.Equal(t, "rate_limit_error", errObj["type"])
	assert.Equal(t, "Resource has been exhausted", errObj["message"])
}

func TestOpenAIToAnthropicError_MapsGeminiStatuses(t *testing.T) {
	cases := map[string]string{
		"RESOURCE_EXHAUSTED":  "rate_limit_error",
		"UNAVAILABLE":         "overloaded_error",
		"DEADLINE_EXCEEDED":   "overloaded_error",
		"INVALID_ARGUMENT":    "invalid_request_error",
		"FAILED_PRECONDITION": "invalid_request_error",
		"OUT_OF_RANGE":        "invalid_request_error",
		"UNAUTHENTICATED":     "authentication_error",
		"PERMISSION_DENIED":   "permission_error",
		"NOT_FOUND":           "not_found_error",
	}
	for status, want := range cases {
		body := []byte(`{"error":{"message":"boom","status":"` + status + `"}}`)
		errObj := anthropicErrObj(t, translate.OpenAIToAnthropicError(body))
		assert.Equalf(t, want, errObj["type"], "status %s", status)
	}
}

func TestOpenAIToAnthropicError_MapsHTTPCodeWhenNoGeminiStatus(t *testing.T) {
	body := []byte(`{"error":{"code":503,"message":"upstream down"}}`)
	errObj := anthropicErrObj(t, translate.OpenAIToAnthropicError(body))
	assert.Equal(t, "overloaded_error", errObj["type"])
}

// A numeric error.code with no error.status must classify the same way the
// Google RPC status mapping does for auth and not-found failures, instead of
// degrading every non-400/429/503 code to api_error.
func TestOpenAIToAnthropicError_MapsAuthAndNotFoundCodes(t *testing.T) {
	cases := map[int]string{
		401: "authentication_error",
		403: "permission_error",
		404: "not_found_error",
	}
	for code, want := range cases {
		body := []byte(`{"error":{"code":` + strconv.Itoa(code) + `,"message":"boom"}}`)
		errObj := anthropicErrObj(t, translate.OpenAIToAnthropicError(body))
		assert.Equalf(t, want, errObj["type"], "code %d", code)
	}
}

// An error with only a message (no OpenAI type, no Gemini status) must not
// surface an empty Anthropic error type.
func TestOpenAIToAnthropicError_MessageOnlyGetsDefaultType(t *testing.T) {
	body := []byte(`{"error":{"message":"something broke"}}`)
	errObj := anthropicErrObj(t, translate.OpenAIToAnthropicError(body))
	assert.Equal(t, "api_error", errObj["type"])
}

// An explicit OpenAI error.type keeps precedence over the Gemini fallback.
func TestOpenAIToAnthropicError_KeepsExplicitType(t *testing.T) {
	body := []byte(`{"error":{"type":"rate_limit_error","message":"slow down","status":"INVALID_ARGUMENT"}}`)
	errObj := anthropicErrObj(t, translate.OpenAIToAnthropicError(body))
	assert.Equal(t, "rate_limit_error", errObj["type"])
}
