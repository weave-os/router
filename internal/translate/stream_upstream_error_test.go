package translate_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type chatToAnthropicRun struct {
	prelude  string
	body     string
	writeErr error
}

func runChatStreamToAnthropic(t *testing.T, frames ...string) chatToAnthropicRun {
	t.Helper()
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, outputLimitChatModel, nil)
	require.NoError(t, w.Prelude(true))
	run := chatToAnthropicRun{prelude: rec.Body.String()}
	for _, frame := range frames {
		if _, err := w.Write([]byte(frame)); err != nil && run.writeErr == nil {
			run.writeErr = err
		}
	}
	require.NoError(t, w.Finalize())
	run.body = rec.Body.String()
	return run
}

func chatErrorFrame(errorObject string) string {
	return fmt.Sprintf(`data: {"error":%s}`+"\n\n", errorObject)
}

func TestAnthropicSSETranslator_ErrorFrameThenDoneFailsInsteadOfEndTurn(t *testing.T) {
	run := runChatStreamToAnthropic(t,
		chatTextFrame("partial"),
		chatErrorFrame(`{"message":"upstream overloaded","type":"server_error","code":503}`),
		chatDoneFrame,
	)

	assert.Contains(t, run.body, "partial")
	assert.NotContains(t, run.body, "event: message_stop")
	assert.NotContains(t, run.body, "end_turn")
	var upstream *providers.UpstreamErrorResponse
	require.ErrorAs(t, run.writeErr, &upstream)
	require.ErrorIs(t, run.writeErr, translate.ErrStreamIncomplete)
	assert.Equal(t, http.StatusServiceUnavailable, upstream.Status)
	assert.EqualValues(t, http.StatusServiceUnavailable, gjson.GetBytes(upstream.Body, "error.code").Int())
	rendered := translate.OpenAIToAnthropicError(upstream.Body)
	assert.Equal(t, "overloaded_error", gjson.GetBytes(rendered, "error.type").Str)
	assert.Equal(t, "upstream overloaded", gjson.GetBytes(rendered, "error.message").Str)
}

func TestAnthropicSSETranslator_ErrorFinishDropsOpenToolCall(t *testing.T) {
	run := runChatStreamToAnthropic(t,
		chatToolCallFrame(truncatedEditArgs),
		chatFinishFrame("error", 5),
	)

	assert.NotContains(t, run.body, "input_json_delta")
	assert.NotContains(t, run.body, `"stop_reason":"tool_use"`)
	assert.NotContains(t, run.body, "event: message_stop")
	var upstream *providers.UpstreamErrorResponse
	require.ErrorAs(t, run.writeErr, &upstream)
	assert.Equal(t, http.StatusBadGateway, upstream.Status)
	rendered := translate.OpenAIToAnthropicError(upstream.Body)
	assert.Equal(t, "api_error", gjson.GetBytes(rendered, "error.type").Str)
	assert.NotEmpty(t, gjson.GetBytes(rendered, "error.message").Str)
}

func TestAnthropicSSETranslator_ErrorFrameBeforeOutputKeepsPreludeRetryable(t *testing.T) {
	cases := []struct {
		name        string
		errorObject string
		wantStatus  int
		wantType    string
	}{
		{"numeric code in the HTTP error range", `{"message":"rate limited","code":429}`, http.StatusTooManyRequests, "rate_limit_error"},
		{"numeric string code", `{"message":"rate limited","code":"500"}`, http.StatusInternalServerError, "api_error"},
		{"symbolic code", `{"message":"rate limited","code":"rate_limit_exceeded"}`, http.StatusBadGateway, "api_error"},
		{"context overflow code", `{"message":"rate limited","code":"context_length_exceeded"}`, http.StatusBadRequest, "invalid_request_error"},
		{"code outside the HTTP error range", `{"message":"rate limited","code":200}`, http.StatusBadGateway, "api_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			run := runChatStreamToAnthropic(t, chatErrorFrame(tc.errorObject), chatDoneFrame)

			assert.Equal(t, run.prelude, run.body)
			var upstream *providers.UpstreamErrorResponse
			require.ErrorAs(t, run.writeErr, &upstream)
			assert.Equal(t, tc.wantStatus, upstream.Status)
			rendered := translate.OpenAIToAnthropicError(upstream.Body)
			assert.Equal(t, tc.wantType, gjson.GetBytes(rendered, "error.type").Str)
			assert.Equal(t, "rate limited", gjson.GetBytes(rendered, "error.message").Str)
		})
	}
}

func TestAnthropicSSETranslator_NullErrorFieldStillEndsTurn(t *testing.T) {
	run := runChatStreamToAnthropic(t,
		`data: {"error":null,"choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":null}]}`+"\n\n",
		chatFinishFrame("stop", 5),
		chatDoneFrame,
	)

	require.NoError(t, run.writeErr)
	assert.Contains(t, run.body, `"stop_reason":"end_turn"`)
	assert.Equal(t, 1, strings.Count(run.body, "event: message_stop\n"))
	assert.NotContains(t, run.body, "event: error")
}
