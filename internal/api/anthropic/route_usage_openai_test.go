package anthropic_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/router"
)

func TestRouteUsageHandler_ReadsAnOpenAIChatCompletionAsCachedAndUncachedInput(t *testing.T) {
	recorder := &fakeRouteUsageRecorder{applied: true}
	body := `{"id":"chatcmpl-1","object":"chat.completion","model":"moonshotai/kimi-k3.1","choices":[{"index":0,"finish_reason":"length","message":{"role":"assistant","content":"..."}}],"usage":{"prompt_tokens":9120,"completion_tokens":450,"total_tokens":9570,"prompt_tokens_details":{"cached_tokens":9000},"completion_tokens_details":{"reasoning_tokens":30}},"served_by":"openai_gateway"}`

	rec := postRouteUsage(t, recorder, "signed-token", body)

	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.Equal(t, router.RouteUsageReport{
		Model:                "moonshotai/kimi-k3.1",
		StopReason:           "length",
		OutputLimitReached:   true,
		InputTokens:          120,
		CacheReadInputTokens: 9000,
		OutputTokens:         450,
		ServedBy:             "openai_gateway",
	}, recorder.report)
}

func TestRouteUsageHandler_ReadsAnOpenAIResponseAsCachedAndUncachedInput(t *testing.T) {
	recorder := &fakeRouteUsageRecorder{applied: true}
	body := `{"id":"resp_1","object":"response","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"model":"deepseek/deepseek-v4-pro","output":[],"usage":{"input_tokens":9120,"input_tokens_details":{"cached_tokens":9000},"output_tokens":450,"output_tokens_details":{"reasoning_tokens":30},"total_tokens":9570}}`

	rec := postRouteUsage(t, recorder, "signed-token", body)

	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.Equal(t, router.RouteUsageReport{
		Model:                "deepseek/deepseek-v4-pro",
		StopReason:           "max_output_tokens",
		OutputLimitReached:   true,
		InputTokens:          120,
		CacheReadInputTokens: 9000,
		OutputTokens:         450,
		ResponseID:           "resp_1",
	}, recorder.report)
}

func TestRouteUsageHandler_CompletedOpenAITurnsDoNotMarkTheOutputLimit(t *testing.T) {
	for name, body := range map[string]string{
		"chat":      `{"model":"m","choices":[{"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`,
		"responses": `{"object":"response","status":"completed","model":"m","usage":{"input_tokens":10,"output_tokens":5}}`,
	} {
		recorder := &fakeRouteUsageRecorder{applied: true}

		rec := postRouteUsage(t, recorder, "signed-token", body)

		require.Equal(t, http.StatusAccepted, rec.Code, name)
		assert.False(t, recorder.report.OutputLimitReached, name)
		assert.Equal(t, 10, recorder.report.InputTokens, name)
		assert.Equal(t, 5, recorder.report.OutputTokens, name)
	}
}

func TestRouteUsageHandler_RejectsInvalidOpenAIUsage(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"cached above prompt": {
			body: `{"model":"m","usage":{"prompt_tokens":10,"completion_tokens":1,"prompt_tokens_details":{"cached_tokens":11}}}`,
			want: `{"error":{"code":"invalid_request","message":"usage.prompt_tokens_details.cached_tokens must not exceed usage.prompt_tokens."}}`,
		},
		"negative completion": {
			body: `{"model":"m","usage":{"prompt_tokens":10,"completion_tokens":-1}}`,
			want: `{"error":{"code":"invalid_request","message":"usage.completion_tokens must be a non-negative integer."}}`,
		},
		"fractional responses cached": {
			body: `{"model":"m","usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":1.5}}}`,
			want: `{"error":{"code":"invalid_request","message":"usage.input_tokens_details.cached_tokens must be a non-negative integer."}}`,
		},
	} {
		recorder := &fakeRouteUsageRecorder{}
		rec := postRouteUsage(t, recorder, "signed-token", tc.body)

		assert.Equal(t, http.StatusBadRequest, rec.Code, name)
		assert.JSONEq(t, tc.want, rec.Body.String(), name)
		assert.Empty(t, recorder.token, name)
	}
}
