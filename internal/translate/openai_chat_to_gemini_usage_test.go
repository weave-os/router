package translate_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/translate"
	usagefacts "weave-os/router/internal/usage"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// OpenAI's completion_tokens already includes reasoning_tokens, while Gemini
// reports thinking beside candidatesTokenCount with totalTokenCount = prompt +
// candidates + thoughts (the inverse of what GeminiToOpenAIResponse does).
const chatUsageWithReasoning = `{"prompt_tokens":100,"completion_tokens":50,"total_tokens":150,"completion_tokens_details":{"reasoning_tokens":30}}`

// xAI reports completion_tokens without the reasoning tokens.
const chatUsageExcludingReasoning = `{"prompt_tokens":100,"completion_tokens":20,"total_tokens":150,"completion_tokens_details":{"reasoning_tokens":30}}`

func assertGeminiUsageSplitsReasoning(t *testing.T, meta gjson.Result) {
	t.Helper()
	require.True(t, meta.IsObject(), "usageMetadata missing")
	assert.EqualValues(t, 100, meta.Get("promptTokenCount").Int())
	assert.EqualValues(t, 20, meta.Get("candidatesTokenCount").Int(), "candidates must exclude the 30 reasoning tokens: %s", meta.Raw)
	assert.EqualValues(t, 30, meta.Get("thoughtsTokenCount").Int())
	assert.EqualValues(t, 150, meta.Get("totalTokenCount").Int())
	assert.Equal(t, 50, usagefacts.ParseGemini(meta).BilledOutputTokens(), "a Gemini reader must see the 50 output tokens the upstream reported")
}

func geminiUsageFromChatBody(t *testing.T, basis usagefacts.OutputBasis, usageJSON string) gjson.Result {
	t.Helper()
	rec := httptest.NewRecorder()
	w := translate.NewOpenAIChatToGeminiWriter(rec, "gpt-5.5")
	w.SetUsageOutputBasis(basis)
	w.WriteHeader(http.StatusOK)
	_, err := w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":` + usageJSON + `}`))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())
	return gjson.Get(rec.Body.String(), "usageMetadata")
}

func geminiUsageFromChatStream(t *testing.T, basis usagefacts.OutputBasis, usageUpdates ...string) gjson.Result {
	t.Helper()
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", "text/event-stream")
	w := translate.NewOpenAIChatToGeminiWriter(rec, "gpt-5.5")
	w.SetUsageOutputBasis(basis)
	w.WriteHeader(http.StatusOK)
	frames := []string{
		`data: {"choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":"stop"}]}`,
	}
	for _, update := range usageUpdates {
		frames = append(frames, `data: {"choices":[],"usage":`+update+`}`)
	}
	frames = append(frames, "data: [DONE]")
	for _, frame := range frames {
		_, err := w.Write([]byte(frame + "\n\n"))
		require.NoError(t, err)
	}
	require.NoError(t, w.Finalize())

	var meta gjson.Result
	for line := range strings.SplitSeq(rec.Body.String(), "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			if m := gjson.Get(data, "usageMetadata"); m.Exists() {
				meta = m
			}
		}
	}
	return meta
}

func TestOpenAIChatToGeminiWriter_PreservesPartialUsage(t *testing.T) {
	meta := geminiUsageFromChatStream(t, usagefacts.OutputUnknown,
		`{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":80}}`,
		`{"completion_tokens":50,"total_tokens":150,"completion_tokens_details":{"reasoning_tokens":30}}`,
	)
	assertGeminiUsageSplitsReasoning(t, meta)
	assert.EqualValues(t, 80, meta.Get("cachedContentTokenCount").Int())
}

func TestOpenAIChatToGeminiWriter_UsageDoesNotDoubleCountReasoning(t *testing.T) {
	for _, tc := range []struct {
		name  string
		basis usagefacts.OutputBasis
		usage string
	}{
		{name: "completion includes reasoning", basis: usagefacts.OutputUnknown, usage: chatUsageWithReasoning},
		{name: "completion excludes reasoning", basis: usagefacts.OutputExcludesReasoning, usage: chatUsageExcludingReasoning},
	} {
		t.Run(tc.name+"/non-stream", func(t *testing.T) {
			assertGeminiUsageSplitsReasoning(t, geminiUsageFromChatBody(t, tc.basis, tc.usage))
		})
		t.Run(tc.name+"/stream", func(t *testing.T) {
			assertGeminiUsageSplitsReasoning(t, geminiUsageFromChatStream(t, tc.basis, tc.usage))
		})
	}
}
