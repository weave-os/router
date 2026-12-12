package proxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
)

type decodedAnthropicError struct {
	Type  string `json:"type"`
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeAnthropicErrorBody(t *testing.T, body []byte) decodedAnthropicError {
	t.Helper()
	var parsed decodedAnthropicError
	require.NoError(t, json.Unmarshal(body, &parsed))
	return parsed
}

func extractSSEDataPayload(t *testing.T, raw string) []byte {
	t.Helper()
	for _, line := range strings.Split(raw, "\n") {
		if payload, found := strings.CutPrefix(line, "data: "); found {
			return []byte(strings.TrimSpace(payload))
		}
	}
	t.Fatalf("missing SSE data line in %q", raw)
	return nil
}

func TestFlushUpstreamErrorAsAnthropic_TranslatesGeminiStatus(t *testing.T) {
	cases := []struct {
		name        string
		httpStatus  int
		upstream    string
		wantType    string
		wantMessage string
	}{
		{
			name:        "resource_exhausted",
			httpStatus:  http.StatusTooManyRequests,
			upstream:    `{"error":{"code":429,"message":"Quota exceeded","status":"RESOURCE_EXHAUSTED"}}`,
			wantType:    "rate_limit_error",
			wantMessage: "Quota exceeded",
		},
		{
			name:        "invalid_argument",
			httpStatus:  http.StatusBadRequest,
			upstream:    `{"error":{"code":400,"message":"Invalid argument","status":"INVALID_ARGUMENT"}}`,
			wantType:    "invalid_request_error",
			wantMessage: "Invalid argument",
		},
		{
			name:        "permission_denied",
			httpStatus:  http.StatusForbidden,
			upstream:    `{"error":{"code":403,"message":"Caller lacks permission","status":"PERMISSION_DENIED"}}`,
			wantType:    "permission_error",
			wantMessage: "Caller lacks permission",
		},
		{
			name:        "array_wrapped_streaming_error",
			httpStatus:  http.StatusServiceUnavailable,
			upstream:    `[{"error":{"code":503,"message":"Model overloaded","status":"UNAVAILABLE"}}]`,
			wantType:    "overloaded_error",
			wantMessage: "Model overloaded",
		},
		{
			name:        "missing_status_maps_from_code",
			httpStatus:  http.StatusInternalServerError,
			upstream:    `{"error":{"code":500,"message":"Transient backend error"}}`,
			wantType:    "api_error",
			wantMessage: "Transient backend error",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			upstreamErr := &providers.UpstreamErrorResponse{
				Status: tc.httpStatus,
				Body:   []byte(tc.upstream),
			}
			flushUpstreamErrorAsAnthropic(recorder, upstreamErr)

			assert.Equal(t, tc.httpStatus, recorder.Code)
			parsed := decodeAnthropicErrorBody(t, recorder.Body.Bytes())
			assert.Equal(t, "error", parsed.Type)
			assert.Equal(t, tc.wantType, parsed.Error.Type)
			assert.Equal(t, tc.wantMessage, parsed.Error.Message)
		})
	}
}

func TestEmitAnthropicSSEErrorEvent_TranslatesGeminiStatus(t *testing.T) {
	cases := []struct {
		name        string
		httpStatus  int
		upstream    string
		wantType    string
		wantMessage string
	}{
		{
			name:        "object_resource_exhausted",
			httpStatus:  http.StatusTooManyRequests,
			upstream:    `{"error":{"code":429,"message":"Resource has been exhausted","status":"RESOURCE_EXHAUSTED"}}`,
			wantType:    "rate_limit_error",
			wantMessage: "Resource has been exhausted",
		},
		{
			name:        "array_unavailable",
			httpStatus:  http.StatusServiceUnavailable,
			upstream:    `[{"error":{"code":503,"message":"Service unavailable","status":"UNAVAILABLE"}}]`,
			wantType:    "overloaded_error",
			wantMessage: "Service unavailable",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			upstreamErr := &providers.UpstreamErrorResponse{
				Status: tc.httpStatus,
				Body:   []byte(tc.upstream),
			}
			err := emitAnthropicSSEErrorEvent(recorder, upstreamErr)
			require.Error(t, err)

			parsed := decodeAnthropicErrorBody(t, extractSSEDataPayload(t, recorder.Body.String()))
			assert.Equal(t, "error", parsed.Type)
			assert.Equal(t, tc.wantType, parsed.Error.Type)
			assert.Equal(t, tc.wantMessage, parsed.Error.Message)
		})
	}
}
