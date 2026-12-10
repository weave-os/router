package translate_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func anthropicTerminalPrefix() string {
	return buildAnthropicSSE("message_start", `{"type":"message_start","message":{"id":"test"}}`) +
		buildAnthropicSSE("content_block_start", `{"index":0,"content_block":{"type":"text","text":""}}`) +
		buildAnthropicSSE("content_block_delta", `{"index":0,"delta":{"type":"text_delta","text":"hello"}}`) +
		buildAnthropicSSE("content_block_stop", `{"index":0}`) +
		buildAnthropicSSE("message_delta", `{"delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`) +
		buildAnthropicSSE("message_stop", `{"type":"message_stop"}`)
}

func TestTrailingAnthropicEvents(t *testing.T) {
	for _, tc := range []struct {
		name, event string
		lateUsage   bool
		wantOutput  int
	}{
		{"duplicate stop", buildAnthropicSSE("message_stop", `{"type":"message_stop"}`), false, 2},
		{"usage", buildAnthropicSSE("message_delta", `{"delta":{},"usage":{"output_tokens":9}}`), true, 9},
		{"usage without delta", buildAnthropicSSE("message_delta", `{"usage":{"output_tokens":9}}`), true, 9},
		{"usage and limit", buildAnthropicSSE("message_delta", `{"delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":9}}`), true, 9},
		{"lower usage", buildAnthropicSSE("message_delta", `{"usage":{"output_tokens":0}}`), true, 2},
	} {
		for ending, tail := range map[string]string{"framed": tc.event, "eof": strings.TrimRight(tc.event, "\n")} {
			t.Run(tc.name+"/"+ending, func(t *testing.T) {
				trailingWrites(t, anthropicTerminalPrefix()+tail, func(t *testing.T, chunks [][]byte) {
					t.Helper()
					rec := httptest.NewRecorder()
					sink := &trailingUsageSink{}
					writer := translate.NewSSETranslator(rec, "model", sink)
					commitUpstreamResponse(writer, true)
					require.NoError(t, writeChunks(writer, chunks))
					require.NoError(t, writer.Finalize())
					body := rec.Body.String()
					before, after, found := strings.Cut(body, "data: [DONE]\n\n")
					require.True(t, found)
					assert.Empty(t, after)
					assert.Equal(t, 1, strings.Count(before, `"finish_reason":"stop"`))
					assert.Equal(t, "stop", writer.Summary().StopReason)
					assert.False(t, sink.outputLimitReached)
					assert.Equal(t, tc.wantOutput, sink.output)
					assert.Equal(t, tc.wantOutput, writer.Summary().OutputTokens)
					if tc.lateUsage {
						assert.Equal(t, 2, sink.calls)
					} else {
						assert.Equal(t, 1, sink.calls)
					}
				})
			})
		}
	}
}

func TestTrailingAnthropicContentRejected(t *testing.T) {
	writer := translate.NewSSETranslator(httptest.NewRecorder(), "model", nil)
	commitUpstreamResponse(writer, true)
	_, err := writer.Write([]byte(anthropicTerminalPrefix()))
	require.NoError(t, err)
	_, err = writer.Write([]byte(buildAnthropicSSE("content_block_delta", `{"delta":{"type":"text_delta","text":"late"}}`)))
	require.ErrorIs(t, err, translate.ErrStreamOrder)
}
