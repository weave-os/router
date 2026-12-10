package translate_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/translate"
)

func TestGeminiToAnthropicError_MapsGoogleRPCStatuses(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		wantType string
		wantMsg  string
	}{
		{"resource_exhausted", `{"error":{"code":429,"message":"Quota exceeded","status":"RESOURCE_EXHAUSTED"}}`, "rate_limit_error", "Quota exceeded"},
		{"invalid_argument", `{"error":{"code":400,"message":"Bad contents","status":"INVALID_ARGUMENT"}}`, "invalid_request_error", "Bad contents"},
		{"failed_precondition", `{"error":{"code":400,"message":"Billing required","status":"FAILED_PRECONDITION"}}`, "invalid_request_error", "Billing required"},
		{"out_of_range", `{"error":{"code":400,"message":"Token limit","status":"OUT_OF_RANGE"}}`, "invalid_request_error", "Token limit"},
		{"unauthenticated", `{"error":{"code":401,"message":"Invalid API key","status":"UNAUTHENTICATED"}}`, "authentication_error", "Invalid API key"},
		{"permission_denied", `{"error":{"code":403,"message":"Forbidden","status":"PERMISSION_DENIED"}}`, "permission_error", "Forbidden"},
		{"not_found", `{"error":{"code":404,"message":"Model not found","status":"NOT_FOUND"}}`, "not_found_error", "Model not found"},
		{"unavailable", `{"error":{"code":503,"message":"Service unavailable","status":"UNAVAILABLE"}}`, "overloaded_error", "Service unavailable"},
		{"internal", `{"error":{"code":500,"message":"Internal failure","status":"INTERNAL"}}`, "api_error", "Internal failure"},
		{"deadline_exceeded", `{"error":{"code":504,"message":"Timed out","status":"DEADLINE_EXCEEDED"}}`, "api_error", "Timed out"},
		{"array_wrapped_lowercase", `[{"error":{"code":429,"message":"Stream quota hit","status":" resource_exhausted "}}]`, "rate_limit_error", "Stream quota hit"},
		{"empty_message_falls_back_to_status", `{"error":{"code":429,"message":"","status":"RESOURCE_EXHAUSTED"}}`, "rate_limit_error", "RESOURCE_EXHAUSTED"},
		{"missing_status_maps_http_code_429", `{"error":{"code":429,"message":"Too many requests"}}`, "rate_limit_error", "Too many requests"},
		{"missing_status_maps_http_code_500", `{"error":{"code":500,"message":"Transient error"}}`, "api_error", "Transient error"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := translate.GeminiToAnthropicError([]byte(tc.body))
			doc := unmarshal(t, out)
			assert.Equal(t, "error", doc["type"])
			errObj, ok := doc["error"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, tc.wantType, errObj["type"])
			assert.Equal(t, tc.wantMsg, errObj["message"])
		})
	}
}

func TestGeminiToAnthropicError_PassthroughNonGeminiAndMalformed(t *testing.T) {
	passthroughs := []struct {
		name string
		body string
	}{
		{"malformed_html", `<html>502 Bad Gateway</html>`},
		{"empty_fields", `{"error":{"code":0,"message":"","status":""}}`},
		{"empty_array", `[]`},
		{"array_without_error", `[{}]`},
		{"non_object_error", `[{"error":"string"}]`},
		{"existing_openai_type_preserved", `{"error":{"type":"rate_limit_error","message":"slow down"}}`},
		{"existing_anthropic_envelope_preserved", `{"type":"error","error":{"type":"invalid_request_error","message":"bad"}}`},
		{"whitespace_status_without_code", `{"error":{"status":"   ","message":"plain"}}`},
		{"numeric_status_without_code", `{"error":{"status":429,"message":"plain"}}`},
	}

	for _, tc := range passthroughs {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(tc.body)
			assert.Equal(t, raw, translate.GeminiToAnthropicError(raw))
		})
	}
}

func TestOpenAIToAnthropicError_HandlesGeminiAndEdgeEnvelopes(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		wantType string
		wantMsg  string
	}{
		{"gemini_object", `{"error":{"code":429,"message":"Resource has been exhausted","status":"RESOURCE_EXHAUSTED"}}`, "rate_limit_error", "Resource has been exhausted"},
		{"gemini_array_padded", `[{"error":{"code":400,"message":"Bad request","status":" invalid_argument "}}]`, "invalid_request_error", "Bad request"},
		{"gemini_array_missing_status_with_code", `[{"error":{"code":500,"message":"Transient error"}}]`, "api_error", "Transient error"},
		{"object_type_precedence", `{"error":{"type":"server_error","status":"INVALID_ARGUMENT","message":"OpenAI wins"}}`, "server_error", "OpenAI wins"},
		{"array_type_precedence", `[{"error":{"type":"authentication_error","status":"INVALID_ARGUMENT","message":"Denied"}}]`, "authentication_error", "Denied"},
		{"message_only_defaults_to_api_error", `{"error":{"message":"provider down"}}`, "api_error", "provider down"},
		{"numeric_status_with_message", `{"error":{"status":429,"message":"upstream failed"}}`, "api_error", "upstream failed"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := unmarshal(t, translate.OpenAIToAnthropicError([]byte(tc.body)))
			assert.Equal(t, "error", doc["type"])
			errObj, ok := doc["error"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, tc.wantType, errObj["type"])
			assert.Equal(t, tc.wantMsg, errObj["message"])
		})
	}

	for _, raw := range []string{`[]`, `[{}]`, `[{"error":"str"}]`, `<html>502</html>`} {
		assert.Equal(t, []byte(raw), translate.OpenAIToAnthropicError([]byte(raw)))
	}
}
