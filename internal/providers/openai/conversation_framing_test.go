package openai

import (
	"fmt"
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
	bigFailure := `{"status":"failed","error":{"code":"context_length_exceeded","message":"` + strings.Repeat("x", 2<<20) + `"}}`
	bigEvent := "data: " + `{"type":"response.failed","response":` + bigFailure + "}"
	for _, tc := range []struct {
		name, contentType, body string
		status                  int
	}{
		{"big_failure_json", "application/json", bigFailure, 400},
		{"big_failure_event_eof", "text/event-stream", bigEvent, 400},
		{"big_failure_event_delimited", "text/event-stream", bigEvent + "\n\n", 400},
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

func TestConversationOutcome_OversizedFailureAcrossChunks(t *testing.T) {
	for _, tc := range []struct{ name, prefix, suffix string }{
		{"json", "", ""},
		{"sse", "data: " + `{"type":"response.failed","response":`, "}\r\n\r\n"},
		{"sse_eof", "data: " + `{"type":"response.failed","response":`, "}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := tc.prefix + `{"error":{"message":"`
			first := start + strings.Repeat("x", responseFrameLimit-len(start)-1) + `\`
			frames := responseFrames{stored: true}
			frames.push([]byte(first))
			frames.push([]byte(`"}\\"`))
			frames.push([]byte(`,"code":"context_length_exceeded"},"status":"failed"`))
			require.Nil(t, frames.failure)
			partial := frames
			if frames.overflow != nil {
				snapshot := *frames.overflow
				partial.overflow = &snapshot
			}
			partial.finish()
			require.True(t, partial.incomplete())
			frames.push([]byte("}" + tc.suffix))
			frames.finish()
			require.False(t, frames.incomplete())
			require.NotNil(t, frames.failure)
			require.Equal(t, http.StatusBadRequest, frames.failure.Status)
			require.True(t, frames.failure.BodyCapped)
			require.Less(t, len(frames.failure.Body), 4096)
			require.Contains(t, string(frames.failure.Body), "context_length_exceeded")
		})
	}
}

func TestConversationOutcome_ManyOutputItems(t *testing.T) {
	const item = `{"type":"message","content":[{"text":"escaped \" ] } ["}]}`
	output := "[" + strings.Repeat(item+",", 40000) + item + "]"
	checkLargeFrames(t, []largeFrameCase{
		{"raw", `{"output":` + output + `,"status":"completed"}`, false, false},
		{"event", `data: {"response":{"output":` + output + `},"type":"response.completed"}` + "\r\n\r\n", false, false},
		{"failure", `{"output":` + output + `,"status":"failed","error":{"code":"context_length_exceeded"}}`, true, false},
		{"event_failure", `data: {"response":{"output":` + output + `,"error":{"code":"context_length_exceeded"}},"type":"response.failed"}`, true, false},
		{"unclosed_object", `{"status":"completed","output":` + output[:len(output)-2] + `]}`, false, true},
		{"crossed_delimiters", `data: {"type":"response.completed","response":{"output":` + output[:len(output)-1] + `,{[}] ]}}` + "\n\n", false, true},
		{"excess_depth", `{"status":"completed","output":` + output[:len(output)-1] + "," + strings.Repeat("[", 10000) + strings.Repeat("]", 10000) + `]}`, false, true},
		{"cut", `data: {"type":"response.completed","response":{"output":` + output[:len(output)-1], false, true},
	})
}

func TestConversationOutcome_LargeNestedObject(t *testing.T) {
	var fields strings.Builder
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&fields, `"field%d":{"description":"%s"},`, i, strings.Repeat("x", 3000))
	}
	text := `"text":{"format":{"schema":{"properties":{` + fields.String() + `"last":{"enum":["}", "{"]}}}}}`
	checkLargeFrames(t, []largeFrameCase{
		{"raw", `{` + text + `,"status":"completed"}`, false, false},
		{"event", `data: {"response":{` + text + `},"type":"response.completed"}` + "\n\n", false, false},
		{"failed", `{` + text + `,"status":"failed","error":{"code":"context_length_exceeded"}}`, true, false},
		{"event_failed", `data: {"response":{` + text + `,"error":{"code":"context_length_exceeded"}},"type":"response.failed"}`, true, false},
		{"cut", `{"status":"completed",` + text, false, true},
		{"mismatch", `{"status":"completed",` + text[:len(text)-1] + `]}`, false, true},
	})
}

type largeFrameCase struct {
	name, body      string
	failed, partial bool
}

func checkLargeFrames(t *testing.T, cases []largeFrameCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			frames := responseFrames{stored: true}
			body := []byte(tc.body)
			for len(body) > 0 {
				n := min(32768, len(body))
				frames.push(body[:n])
				body = body[n:]
			}
			frames.finish()
			require.Equal(t, tc.partial, frames.incomplete())
			if tc.failed {
				require.NotNil(t, frames.failure)
				require.Equal(t, http.StatusBadRequest, frames.failure.Status)
			} else {
				require.Nil(t, frames.failure)
			}
		})
	}
}
