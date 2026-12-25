package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/providers"

	"github.com/stretchr/testify/require"
)

func TestConversationOutcome_ResponseFraming(t *testing.T) {
	large := "{\n\n" + `"text":"` + strings.Repeat("x", (2<<20)+57) + `","output":[{"text":"ok"}`
	const failure = "event: response.failed\r\ndata: " + `{"type":"response.failed",` + "\r\ndata: " + `"response":{"error":{"code":"context_length_exceeded"}}}`
	const created = "event: response.created\ndata: " + `{"type":"response.created","response":{"status":"in_progress"}}` + "\n\n"
	const complete = "data: " + `{"type":"response.completed","response":{"status":"completed"}}`
	for _, tc := range []struct {
		name, contentType, body string
		status                  int
	}{
		{"large_complete", "application/json", large + "]}", 200},
		{"large_missing_outer_brace", "application/json", large + "]", 502},
		{"large_nested_object_only", "application/json", large, 502},
		{"large_cut_in_string", "application/json", large + ` ,{"text":"}`, 502},
		{"multiline_failure", "text/event-stream", failure + "\r\n\r\n", 400},
		{"multiline_failure_at_eof", "text/event-stream", failure, 400},
		{"created_only", "text/event-stream", created, 502},
		{"completed_at_eof", "text/event-stream", created + complete, 200},
		{"completed", "text/event-stream", created + complete + "\n\n", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			err := proxyStoredConversation(t, t.Context(), NewClient("fixture-only", server.URL))
			switch tc.status {
			case 200:
				require.NoError(t, err)
			case 502:
				require.ErrorIs(t, err, providers.ErrConversationOutcomeUnknown)
				require.False(t, providers.IsRetryable(err))
			case 400:
				var upstream *providers.UpstreamErrorResponse
				require.ErrorAs(t, err, &upstream)
				require.Equal(t, tc.status, upstream.Status)
				require.Contains(t, string(upstream.Body), "context_length_exceeded")
			}
		})
	}
}

func TestConversationOutcome_FrameBoundaries(t *testing.T) {
	const complete = `{"type":"response.completed","response":{"status":"completed"}}`
	for _, tc := range []struct {
		name, body string
		unknown    bool
	}{
		{"empty", "", true},
		{"whitespace", " \t\r\n", true},
		{"complete JSON", complete, false},
		{"partial JSON", `{"id":"r"`, true},
		{"complete final event", "data: " + complete, false},
		{"multi-line data", "data: {\r\ndata: \"type\":\"response.completed\"}", false},
		{"partial event", "data: " + `{"type":"response.completed"`, true},
		{"done after completion", "data: " + complete + "\n\ndata: [DONE]", false},
		{"incomplete terminal", `data: {"type":"response.incomplete"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for i := 0; i <= len(tc.body); i++ {
				frames := responseFrames{stored: true}
				frames.push([]byte(tc.body[:i]))
				frames.push([]byte(tc.body[i:]))
				frames.finish()
				require.Equal(t, tc.unknown, frames.incomplete(), "split %d", i)
			}
		})
	}
}

func TestConversationOutcome_OversizedTerminal(t *testing.T) {
	for _, prefix := range []string{"", "data: "} {
		for _, suffix := range []string{"", "\n\n"} {
			start := prefix + `{"type":"response.completed","response":{"text":"`
			first := start + strings.Repeat("x", responseFrameLimit-len(start)-1) + `\`
			for _, truncated := range []bool{false, true} {
				frames := responseFrames{stored: true}
				frames.push([]byte(first))
				frames.push([]byte(`"}[{\\"}`))
				frames.push([]byte(strings.Repeat(" ", responseFrameLimit+10)))
				if !truncated {
					frames.push([]byte("}" + suffix))
				}
				frames.finish()
				require.LessOrEqual(t, len(frames.pending), responseFrameLimit)
				require.Equal(t, truncated, frames.incomplete(), "prefix=%q suffix=%q", prefix, suffix)
			}
		}
	}
}
