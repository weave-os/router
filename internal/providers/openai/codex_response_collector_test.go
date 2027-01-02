package openai

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/providers"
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

func TestCodexResponseCollector_FailureAtEOF(t *testing.T) {
	const failure = `{"status":"failed","error":{"code":"context_length_exceeded"}}`
	const frame = "event: response.failed\r\ndata: " + `{"type":"response.failed",` + "\r\ndata: " + `"response":` + failure + "}"
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"framed", frame + "\r\n\r\n", 400},
		{"eof", frame, 400},
		{"error", "data: " + `{"type":"error","code":"server_error"}`, 502},
		{"raw", failure, 400},
		{"raw_id_only", `{"id":"synthetic"}`, 0},
		{"raw_empty", "{}", 0},
		{"raw_progress", `{"id":"synthetic","status":"in_progress"}`, 0},
		{"raw_progress_framed", `{"status":"in_progress"}` + "\n\n", 0},
		{"raw_framed_after_created", "data: " + `{"type":"response.created"}` + "\n\n" + failure + "\n\n", 400},
		{"completion_then_failure", "data: " + `{"type":"response.completed","response":{"status":"completed"}}` + "\n\n" + frame, 400},
		{"truncated_framed", frame[:len(frame)-1] + "\r\n\r\n", 0},
		{"raw_after_created", "data: " + `{"type":"response.created"}` + "\n\n" + failure, 400},
		{"failure_then_completion", frame + "\r\n\r\ndata: " + `{"type":"response.completed","response":{"status":"completed"}}` + "\n\n", 400},
		{"truncated", frame[:len(frame)-1], 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for split := 0; split <= len(tc.body); split++ {
				rec := httptest.NewRecorder()
				c := newCodexResponseCollector(rec)
				_, err := c.Write([]byte(tc.body[:split]))
				require.NoError(t, err)
				_, err = c.Write([]byte(tc.body[split:]))
				require.NoError(t, err)
				err = c.finish()
				require.Empty(t, rec.Body.String())
				require.Empty(t, rec.Header())
				if tc.status == 0 {
					require.ErrorIs(t, err, translate.ErrStreamIncomplete)
					continue
				}
				var upstream *providers.UpstreamErrorResponse
				require.ErrorAs(t, err, &upstream, "split %d", split)
				require.Equal(t, tc.status, upstream.Status)
				if tc.status == 400 {
					require.Contains(t, string(upstream.Body), "context_length_exceeded")
				}
			}
		})
	}
}

// A blank line delivers the raw body during Write. Without it, finish receives the body.
func TestCodexResponseCollector_RawAfterKeepalive(t *testing.T) {
	const body = `{"status":"completed","output":[]}`
	for _, end := range []string{"", "\n", "\n\n", "\r\n\r\n"} {
		rec := httptest.NewRecorder()
		c := newCodexResponseCollector(rec)
		_, err := c.Write([]byte(": ping\n\n" + body + end))
		require.NoError(t, err)
		require.NoError(t, c.finish())
		require.JSONEq(t, body, rec.Body.String())
	}
}

func BenchmarkCodexResponseCollectorFragmented(b *testing.B) {
	for _, size := range []int{64, 256, 1024} {
		body := []byte("data: " + `{"type":"response.output_text.delta","delta":"` + strings.Repeat("x", size*1024) + `"}` + "\n\ndata: " + `{"type":"response.completed","response":{"status":"completed","output":[]}}` + "\n\n")
		b.Run(fmt.Sprintf("%dKiB", size), func(b *testing.B) {
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			for b.Loop() {
				c := newCodexResponseCollector(httptest.NewRecorder())
				for i := 0; i < len(body); i += 4096 {
					end := min(i+4096, len(body))
					if _, err := c.Write(body[i:end]); err != nil {
						b.Fatal(err)
					}
				}
				if err := c.finish(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// Ignore a malformed duplicate so it cannot erase an earlier valid completion.
// Without a prior completion, the same stream must remain incomplete.
func TestCodexResponseCollector_MalformedTerminalCannotReplaceValidCompletion(t *testing.T) {
	const response = `{"status":"completed","output":[]}`
	const valid = "data: " + `{"type":"response.completed","response":` + response + "}\n\n"
	for _, bad := range []string{
		`{"type":"response.completed"}`,
		`{"type":"response.completed","response":null}`,
		`{"type":"response.incomplete","response":[]}`,
		`{"type":"response.completed","response":"broken"}`,
	} {
		for _, prefix := range []string{"", valid} {
			for _, end := range []string{"", "\n\n"} {
				rec := httptest.NewRecorder()
				c := newCodexResponseCollector(rec)
				_, err := c.Write([]byte(prefix + "data: " + bad + end))
				require.NoError(t, err)
				err = c.finish()
				if prefix == "" {
					require.ErrorIs(t, err, translate.ErrStreamIncomplete, "%s", bad)
					require.Empty(t, rec.Body.String())
					require.Empty(t, rec.Header())
				} else {
					require.NoError(t, err, "%s", bad)
					require.JSONEq(t, response, rec.Body.String())
				}
			}
		}
	}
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
