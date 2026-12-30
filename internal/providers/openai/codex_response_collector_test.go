package openai

import (
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodexResponseCollector_MarksUpstreamProgress(t *testing.T) {
	c := newCodexResponseCollector(httptest.NewRecorder())
	var output, reasoning int
	require.True(t, c.ArmOutputProgress(func() { output++ }))
	require.True(t, c.ArmReasoningProgress(func() { reasoning++ }))

	_, err := c.Write([]byte(
		"data: {\"type\":\"response.created\",\"response\":{\"id\":\"r\",\"output\":[]}}\n\n" +
			"data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"type\":\"reasoning\"}}\n\n" +
			"data: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"hm\"}\n\n" +
			"data: {\"type\":\"response.output_text.delta\",\"delta\":\"Hi\"}\n\n" +
			"data: {\"type\":\"response.function_call_arguments.delta\",\"delta\":\"{}\"}\n\n",
	))
	require.NoError(t, err)

	assert.Equal(t, 2, output, "text and tool-argument deltas are output progress")
	assert.Equal(t, 2, reasoning, "reasoning item and summary delta are reasoning progress")
}

func TestCodexResponseCollector_MissingTerminalIsStreamIncomplete(t *testing.T) {
	c := newCodexResponseCollector(httptest.NewRecorder())
	_, err := c.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"Hi\"}\n\n"))
	require.NoError(t, err)

	assert.ErrorIs(t, c.finish(), translate.ErrStreamIncomplete)
}

func TestCodexResponseCollector_FragmentedCompletion(t *testing.T) {
	const response = `{"id":"resp_1","status":"completed","output":[]}`
	const terminal = `data: {"type":"response.completed","response":` + response + `}`
	const toolDelta = `data: {"type":"response.function_call_arguments.delta","delta":"`
	for _, tc := range []struct {
		name   string
		end    string
		framed bool
	}{
		{"complete CRLF record", "\r\n\r\n", true},
		{"partial CRLF separator", "\r\n\r", false},
		{"no separator", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			collector := newCodexResponseCollector(rec)
			var output int
			require.True(t, collector.ArmOutputProgress(func() { output++ }))
			delta := toolDelta + strings.Repeat("x", 300<<10) + `"}` + "\r\n\r"
			for offset := 0; offset < len(delta); offset += 4096 {
				chunk := delta[offset:min(offset+4096, len(delta))]
				n, err := collector.Write([]byte(chunk))
				require.NoError(t, err)
				require.Equal(t, len(chunk), n)
			}
			require.Zero(t, output)
			_, err := collector.Write([]byte("\n" + terminal[:24]))
			require.NoError(t, err)
			require.Equal(t, 1, output)
			tail := terminal[24:] + tc.end
			_, err = collector.Write([]byte(tail[:len(tail)-1]))
			require.NoError(t, err)
			require.Empty(t, collector.response)
			_, err = collector.Write([]byte(tail[len(tail)-1:]))
			require.NoError(t, err)
			if tc.framed {
				require.Equal(t, response, string(collector.response))
			} else {
				require.Empty(t, collector.response)
			}
			require.Empty(t, rec.Body.String())
			require.NoError(t, collector.finish())
			require.Equal(t, response, rec.Body.String())
			require.Equal(t, "application/json", rec.Header().Get("Content-Type"))
			require.Equal(t, 1, output)
		})
	}
}
