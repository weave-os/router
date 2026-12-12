package translate_test

import (
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const geminiFailureFinishUsage = `"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":0,"totalTokenCount":12}`

var geminiFailureFinishReasons = []string{"MALFORMED_FUNCTION_CALL", "UNEXPECTED_TOOL_CALL", "NO_IMAGE", "SYNTHETIC_UNKNOWN_REASON"}

type geminiFinishCase struct{ reason, want string }

var geminiNonFailureFinishes = []geminiFinishCase{
	{"STOP", "stop"},
	{"MAX_TOKENS", "length"},
	{"SAFETY", "content_filter"},
	{"LANGUAGE", "stop"},
	{"IMAGE_SAFETY", "stop"},
	{"IMAGE_PROHIBITED_CONTENT", "stop"},
	{"IMAGE_RECITATION", "stop"},
	{"IMAGE_OTHER", "stop"},
	{"MODEL_ARMOR", "stop"},
	{"ESCALATION", "stop"},
	{"PUP_LIMITED_DISABLED", "stop"},
	{"CONTINUATION", "stop"},
}

func geminiPartlessFinish(reason string) string {
	return `{"candidates":[{"finishReason":"` + reason + `"}],` + geminiFailureFinishUsage + `}`
}

func newGeminiFinishTranslator(streaming bool) (*translate.GeminiToOpenAISSETranslator, *httptest.ResponseRecorder) {
	rec := httptest.NewRecorder()
	tr := translate.NewGeminiToOpenAISSETranslator(rec, "gemini-x", nil)
	commitUpstreamResponse(tr, streaming)
	return tr, rec
}

func TestGeminiStream_FailureFinishWithoutOutputIsRetryable(t *testing.T) {
	for _, reason := range geminiFailureFinishReasons {
		t.Run(reason, func(t *testing.T) {
			tr, rec := newGeminiFinishTranslator(true)
			_, err := tr.Write(geminiSSE(geminiPartlessFinish(reason)))
			require.ErrorIs(t, err, providers.ErrUpstreamEmptyCompletion)
			assert.True(t, providers.IsRetryable(err))
			assert.Empty(t, rec.Body.String())
		})
	}
}

func TestGeminiStream_FailureFinishThroughAnthropicIsNotEndTurn(t *testing.T) {
	rec := httptest.NewRecorder()
	anthropic := translate.NewAnthropicSSETranslator(rec, "gemini-x", nil)
	require.NoError(t, anthropic.Prelude(true))
	prelude := rec.Body.String()
	gemini := translate.NewGeminiToOpenAISSETranslator(anthropic, "gemini-x", nil)
	commitUpstreamResponse(gemini, true)
	_, err := gemini.Write(geminiSSE(geminiPartlessFinish("MALFORMED_FUNCTION_CALL")))
	require.ErrorIs(t, err, providers.ErrUpstreamEmptyCompletion)
	assert.Equal(t, prelude, rec.Body.String())
}

func TestGeminiStream_UsageBeforeFailureFinishIsRetryable(t *testing.T) {
	tr, rec := newGeminiFinishTranslator(true)
	_, err := tr.Write(geminiSSE(`{` + geminiFailureFinishUsage + `}`))
	require.NoError(t, err)
	_, err = tr.Write(geminiSSE(`{"candidates":[{"finishReason":"MALFORMED_FUNCTION_CALL"}]}`))
	require.ErrorIs(t, err, providers.ErrUpstreamEmptyCompletion)
	assert.True(t, providers.IsRetryable(err))
	assert.Empty(t, rec.Body.String())
}

func TestGeminiStream_UsageBeforeOutputRidesTheNextChunk(t *testing.T) {
	tr, rec := newGeminiFinishTranslator(true)
	_, err := tr.Write(geminiSSE(`{` + geminiFailureFinishUsage + `}`))
	require.NoError(t, err)
	require.Empty(t, rec.Body.String())
	_, err = tr.Write(geminiSSE(`{"candidates":[{"content":{"parts":[{"text":"hi"}]},"finishReason":"STOP"}]}`))
	require.NoError(t, err)
	require.NoError(t, tr.Finalize())
	assert.Contains(t, rec.Body.String(), `"prompt_tokens":12`)
}

func TestGeminiStream_FailureFinishAfterOutputKeepsStop(t *testing.T) {
	for name, tc := range map[string]struct{ part, want string }{
		"text": {`{"text":"partial"}`, `"content":"partial"`},
		"tool": {`{"functionCall":{"name":"lookup","args":{"q":"x"}}}`, `"name":"lookup"`},
	} {
		t.Run(name, func(t *testing.T) {
			tr, rec := newGeminiFinishTranslator(true)
			_, err := tr.Write(geminiSSE(`{"candidates":[{"content":{"parts":[` + tc.part + `]}}]}`))
			require.NoError(t, err)
			_, err = tr.Write(geminiSSE(geminiPartlessFinish("MALFORMED_FUNCTION_CALL")))
			require.NoError(t, err)
			require.NoError(t, tr.Finalize())
			body := rec.Body.String()
			assert.Contains(t, body, tc.want)
			assert.Contains(t, body, `"finish_reason":"stop"`)
			assert.Contains(t, body, "data: [DONE]")
		})
	}
}

func TestGeminiStream_OrdinaryFinishWithoutOutputStillCompletes(t *testing.T) {
	for _, tc := range geminiNonFailureFinishes {
		t.Run(tc.reason, func(t *testing.T) {
			tr, rec := newGeminiFinishTranslator(true)
			_, err := tr.Write(geminiSSE(geminiPartlessFinish(tc.reason)))
			require.NoError(t, err)
			require.NoError(t, tr.Finalize())
			body := rec.Body.String()
			assert.Contains(t, body, `"finish_reason":"`+tc.want+`"`)
			assert.Contains(t, body, "data: [DONE]")
		})
	}
}

func TestGeminiToOpenAIResponse_FailureFinishWithoutOutputIsRetryable(t *testing.T) {
	for _, reason := range geminiFailureFinishReasons {
		t.Run(reason, func(t *testing.T) {
			out, err := translate.GeminiToOpenAIResponse([]byte(geminiPartlessFinish(reason)), "gemini-x")
			require.ErrorIs(t, err, providers.ErrUpstreamEmptyCompletion)
			assert.True(t, providers.IsRetryable(err))
			assert.Nil(t, out)
		})
	}
}

func TestGeminiSSETranslator_NonStreamingFailureFinishWritesNothing(t *testing.T) {
	tr, rec := newGeminiFinishTranslator(false)
	_, err := tr.Write([]byte(geminiPartlessFinish("MALFORMED_FUNCTION_CALL")))
	require.NoError(t, err)
	require.ErrorIs(t, tr.Finalize(), providers.ErrUpstreamEmptyCompletion)
	assert.Empty(t, rec.Body.String())
}

func TestGeminiToOpenAIResponse_FailureFinishAfterTextKeepsStop(t *testing.T) {
	body := []byte(`{"candidates":[{"content":{"parts":[{"text":"partial"}]},"finishReason":"MALFORMED_FUNCTION_CALL"}]}`)
	out, err := translate.GeminiToOpenAIResponse(body, "gemini-x")
	require.NoError(t, err)
	assert.Equal(t, "stop", firstChoice(t, unmarshal(t, out))["finish_reason"])
}

func TestGeminiToOpenAIResponse_OrdinaryFinishWithoutOutputStillCompletes(t *testing.T) {
	for _, tc := range append([]geminiFinishCase{{"", "stop"}}, geminiNonFailureFinishes...) {
		t.Run(tc.reason, func(t *testing.T) {
			out, err := translate.GeminiToOpenAIResponse([]byte(geminiPartlessFinish(tc.reason)), "gemini-x")
			require.NoError(t, err)
			assert.Equal(t, tc.want, firstChoice(t, unmarshal(t, out))["finish_reason"])
		})
	}
}
