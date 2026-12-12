package translate_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/translate"
	providerusage "weave-os/router/internal/usage"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type trailingUsageSink struct {
	fakeUsageSink
	calls int
}

func (sink *trailingUsageSink) RecordProviderUsage(update providerusage.Facts) {
	sink.calls++
	sink.fakeUsageSink.RecordProviderUsage(update)
}

func trailingWrites(t *testing.T, stream string, check func(*testing.T, [][]byte)) {
	t.Helper()
	body := []byte(stream)
	t.Run("whole", func(t *testing.T) { check(t, [][]byte{body}) })
	t.Run("byte", func(t *testing.T) { check(t, chunkEvery(body, 1)) })
	t.Run("random", func(t *testing.T) {
		var chunks [][]byte
		fragmentSizes := []int{3, 17, 5, 29, 11, 7}
		fragmentIndex := 0
		for start := 0; start < len(body); {
			end := min(len(body), start+fragmentSizes[fragmentIndex%len(fragmentSizes)])
			chunks = append(chunks, body[start:end])
			start = end
			fragmentIndex++
		}
		check(t, chunks)
	})
}

func openAITerminalPrefix() string {
	return openAIChunk(`"choices":[{"delta":{"content":"hello"}}]`) +
		openAIChunk(`"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2}`)
}

func TestTrailingOpenAIChunks(t *testing.T) {
	const usageFields = `"usage":{"prompt_tokens":11,"completion_tokens":7}`
	for name, fields := range map[string]string{
		"duplicate finish":     `"choices":[{"delta":{},"finish_reason":"stop"}],` + usageFields,
		"different finish":     `"choices":[{"delta":{},"finish_reason":"length"}],` + usageFields,
		"finish without delta": `"choices":[{"finish_reason":"stop"}],` + usageFields,
		"empty content":        `"choices":[{"delta":{"role":"assistant","content":""}}],` + usageFields,
		"empty tool calls":     `"choices":[{"delta":{"tool_calls":[]}}],` + usageFields,
		"empty choices":        `"choices":[],` + usageFields,
		"no choices":           usageFields,
		"empty delta":          `"choices":[{"delta":{}}],` + usageFields,
	} {
		trailing := openAIChunk(fields)
		for end, tail := range map[string]string{"done": trailing + "data: [DONE]\n\n", "eof": strings.TrimRight(trailing, "\n")} {
			t.Run(name+"/"+end, func(t *testing.T) {
				trailingWrites(t, openAITerminalPrefix()+tail, checkTrailingOpenAIUsage)
			})
		}
	}
}

func TestTrailingOpenAIDoneAtEOF(t *testing.T) {
	stream := openAITerminalPrefix() + openAIChunk(`"usage":{"prompt_tokens":11,"completion_tokens":7}`) + "data: [DONE]"
	trailingWrites(t, stream, checkTrailingOpenAIUsage)
}

func checkTrailingOpenAIUsage(t *testing.T, chunks [][]byte) {
	t.Helper()
	rec := httptest.NewRecorder()
	sink := &trailingUsageSink{}
	writer := translate.NewAnthropicSSETranslator(rec, "model", sink)
	commitUpstreamResponse(writer, true)
	require.NoError(t, writeChunks(writer, chunks))
	require.NoError(t, writer.Finalize())
	body := rec.Body.String()
	assert.NotContains(t, body, "event: error")
	assert.Equal(t, 1, strings.Count(body, "event: message_stop\n"))
	require.Equal(t, 1, strings.Count(body, "event: message_delta\n"))
	_, final, _ := strings.Cut(body, "event: message_delta\ndata: ")
	data, _, _ := strings.Cut(final, "\n")
	assert.Equal(t, int64(11), gjson.Get(data, "usage.input_tokens").Int())
	assert.Equal(t, int64(7), gjson.Get(data, "usage.output_tokens").Int())
	assert.Equal(t, "end_turn", gjson.Get(data, "delta.stop_reason").Str)
	assert.Equal(t, "stop", writer.Summary().UpstreamFinishReason)
	assert.Equal(t, 2, sink.calls)
	assert.False(t, sink.outputLimitReached)
}

func TestTrailingOpenAIOutputBeforeDone(t *testing.T) {
	for _, delta := range []string{`{"content":"x"}`, `{"reasoning":"x"}`, `{"reasoning_content":"x"}`, `{"tool_calls":[{}]}`, `{"tool_calls":[{"function":{"name":"f"}}]}`} {
		t.Run(delta, func(t *testing.T) {
			writer := translate.NewAnthropicSSETranslator(httptest.NewRecorder(), "model", nil)
			commitUpstreamResponse(writer, true)
			_, err := writer.Write([]byte(openAITerminalPrefix()))
			require.NoError(t, err)
			_, err = writer.Write([]byte(openAIChunk(`"choices":[{"delta":` + delta + `}]`)))
			require.ErrorIs(t, err, translate.ErrStreamOrder)
		})
	}
}

func TestTrailingOpenAIAfterDone(t *testing.T) {
	for _, tc := range []struct {
		fields  string
		wantErr error
	}{
		{`"choices":[{"delta":{"content":"late"}}]`, translate.ErrStreamOrder},
		{`"usage":{"completion_tokens":9}`, nil},
		{`"choices":[{"finish_reason":"length"}]`, nil},
	} {
		t.Run(tc.fields, func(t *testing.T) {
			rec := httptest.NewRecorder()
			sink := &trailingUsageSink{}
			writer := translate.NewAnthropicSSETranslator(rec, "model", sink)
			commitUpstreamResponse(writer, true)
			_, err := writer.Write([]byte(openAITerminalPrefix() + "data: [DONE]\n\n"))
			require.NoError(t, err)
			before := rec.Body.String()
			_, err = writer.Write([]byte(openAIChunk(tc.fields)))
			require.ErrorIs(t, err, tc.wantErr)
			require.NoError(t, writer.Finalize())
			assert.Equal(t, before, rec.Body.String())
			assert.Equal(t, 1, sink.calls)
			assert.False(t, sink.outputLimitReached)
		})
	}
}

func TestTrailingGeminiUsageThroughAnthropic(t *testing.T) {
	rec := httptest.NewRecorder()
	anthropic := translate.NewAnthropicSSETranslator(rec, "model", nil)
	require.NoError(t, anthropic.Prelude(true))
	gemini := translate.NewGeminiToOpenAISSETranslator(anthropic, "model", nil)
	anthropic.SetUsageSource(gemini.UsageFacts)
	commitUpstreamResponse(gemini, true)
	_, err := gemini.Write([]byte(`data: {"candidates":[{"content":{"parts":[{"text":"hello"}]},"finishReason":"STOP"}]}` + "\n\n" +
		`data: {"usageMetadata":{"promptTokenCount":11,"candidatesTokenCount":7,"totalTokenCount":18}}` + "\n\n"))
	require.NoError(t, err)
	require.NoError(t, gemini.Finalize())
	require.NoError(t, anthropic.Finalize())
	assert.NotContains(t, rec.Body.String(), "event: error")
	assert.Equal(t, 1, strings.Count(rec.Body.String(), "event: message_stop\n"))
}
