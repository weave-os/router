package proxy_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/providers/openai"
	"weave-os/router/internal/proxy"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"weave-os/router/internal/jsonpath"
)

type conversationOutcomeCase struct {
	partialBody                                   string
	name                                          string
	conversation, accepted, appendFirst, rejected bool
	committed, truncatedFailure, cleanEOF         bool
}

type conversationOutcomeFixture struct {
	t              *testing.T
	mode           conversationOutcomeCase
	stream         bool
	mu             sync.Mutex
	calls, appends int
}

func (f *conversationOutcomeFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	request, err := io.ReadAll(r.Body)
	assert.NoError(f.t, err)
	assert.Equal(f.t, "/v1/responses", r.URL.Path)
	assert.Equal(f.t, "one logical turn", jsonpath.GetBytes(request, "input").Str)
	assert.Equal(f.t, f.mode.conversation, jsonpath.GetBytes(request, "conversation").Str == "conv_outcome_fixture")
	if f.calls == 1 && f.mode.rejected {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"type":"rate_limit_error","message":"fixture rejected before execution"}}`)
		return
	}
	if f.calls == 1 {
		f.dropConnection(w)
		return
	}
	if f.mode.conversation {
		f.appends++
	}
	response := `{"id":"resp_replay","object":"response","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"replay succeeded"}]}],"usage":{"input_tokens":128,"output_tokens":9}}`
	if f.stream {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":"+response+"}\n\n")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, response)
}

func (f *conversationOutcomeFixture) dropConnection(w http.ResponseWriter) {
	if f.mode.appendFirst {
		f.appends++
	}
	if f.mode.accepted {
		contentType, partial := "application/json", `{"id":"resp_interrupted"`
		if f.stream {
			contentType, partial = "text/event-stream", "event: response.completed\ndata: {\"type\":\"response.completed\""
		}
		if f.mode.truncatedFailure {
			partial = `{"status":"failed","error":{"code":"context_len`
		}
		if f.mode.committed {
			partial = "event: response.created\ndata: " + `{"type":"response.created","sequence_number":0,"response":{"id":"resp_fixture","status":"in_progress"}}` + "\n\n" +
				"event: response.output_text.delta\ndata: " + `{"type":"response.output_text.delta","sequence_number":1,"delta":"partial output"}` + "\n\n" + partial
		}
		if f.mode.partialBody != "" {
			partial = f.mode.partialBody
		}
		w.Header().Set("Content-Type", contentType)
		if f.mode.cleanEOF {
			_, _ = io.WriteString(w, partial)
			return
		}
		w.Header().Set("Content-Length", "4096")
		_, _ = io.WriteString(w, partial)
		err := http.NewResponseController(w).Flush()
		if err != nil {
			f.t.Errorf("flush partial response: %v", err)
		}
	}
	panic(http.ErrAbortHandler)
}

func (f *conversationOutcomeFixture) counts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.appends
}

func TestResponsesConversation_UnknownOutcome(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, mode := range []conversationOutcomeCase{
			{name: "no_headers_before_append", conversation: true},
			{name: "no_headers_after_append", conversation: true, appendFirst: true},
			{name: "partial_terminal_before_append", conversation: true, accepted: true},
			{name: "partial_terminal_after_append", conversation: true, accepted: true, appendFirst: true},
			{name: "truncated_json_clean_eof", conversation: true, accepted: true, appendFirst: true, cleanEOF: true},
			{name: "explicit_rejection", conversation: true, rejected: true},
			{name: "stateless_drop"},
		} {
			t.Run(fmt.Sprintf("stream_%t/%s", stream, mode.name), func(t *testing.T) {
				verifyConversationOutcome(t, stream, mode)
			})
		}
	}
}

func TestResponsesConversation_TruncatedFailureDoesNotReplay(t *testing.T) {
	verifyConversationOutcome(t, false, conversationOutcomeCase{
		conversation: true, accepted: true, appendFirst: true, truncatedFailure: true,
	})
}

func TestResponsesConversation_CleanEOFWithoutTerminal(t *testing.T) {
	verifyConversationOutcome(t, true, conversationOutcomeCase{
		conversation: true, accepted: true, appendFirst: true, cleanEOF: true, committed: true,
		partialBody: "event: response.created\ndata: " + `{"type":"response.created","response":{"id":"resp_fixture","status":"in_progress"}}` + "\n\n",
	})
	verifyConversationOutcome(t, false, conversationOutcomeCase{
		conversation: true, accepted: true, appendFirst: true, cleanEOF: true,
		partialBody: `{"output":[{"text":"` + strings.Repeat("x", 2<<20) + `"}`,
	})
}

func TestResponsesConversation_TruncatedTerminalAfterOutputAtCleanEOF(t *testing.T) {
	verifyConversationOutcome(t, true, conversationOutcomeCase{
		conversation: true, accepted: true, appendFirst: true, cleanEOF: true, committed: true,
	})
}

func TestResponsesConversation_TruncatedFailureAtCleanEOF(t *testing.T) {
	verifyConversationOutcome(t, false, conversationOutcomeCase{
		conversation: true, accepted: true, appendFirst: true, truncatedFailure: true, cleanEOF: true,
	})
}

func TestResponsesConversation_UnknownOutcomeAfterOutput(t *testing.T) {
	verifyConversationOutcome(t, true, conversationOutcomeCase{conversation: true, accepted: true, appendFirst: true, committed: true})
}

func verifyConversationOutcome(t *testing.T, stream bool, mode conversationOutcomeCase) {
	t.Helper()
	f := &conversationOutcomeFixture{t: t, stream: stream, mode: mode}
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	defer server.Close()
	repo := &capturingBillingRepo{}
	svc := proxy.WithDeps(openAIChatService(openai.NewClient("fixture-only", server.URL)), proxy.Deps{Telemetry: proxy.TelemetryDeps{Billing: billing.NewService(repo)}})
	conversation := ""
	if mode.conversation {
		conversation = `,"conversation":"conv_outcome_fixture"`
	}
	body := fmt.Sprintf(`{"model":"gpt-5.6-luna","stream":%t,"input":"one logical turn"%s}`, stream, conversation)
	require.True(t, jsonpath.Valid(body))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader(body))
	rec := httptest.NewRecorder()
	err := svc.ProxyOpenAIResponses(proxyContextWithExternalID(t, "unknown-outcome-fixture"), []byte(body), rec, req)
	calls, appends := f.counts()
	debits := len(repo.recordedDebits())
	response := rec.Result()
	defer func() { _ = response.Body.Close() }()
	code := jsonpath.Get(rec.Body.String(), "error.code").Str
	if mode.committed {
		_, frame, _ := strings.Cut(rec.Body.String(), "event: response.failed\ndata: ")
		code = jsonpath.Get(frame, "response.error.code").Str
	}
	t.Logf("calls=%d appends=%d debits=%d http=%d retry_header=%q code=%q", calls, appends, debits, response.StatusCode, response.Header.Get("X-Should-Retry"), code)
	if !mode.conversation || mode.rejected {
		require.NoError(t, err)
		assert.Equal(t, 2, calls)
		assert.Equal(t, 1, debits)
		assert.Contains(t, rec.Body.String(), "resp_replay")
		return
	}
	require.Error(t, err)
	assert.Equal(t, 1, calls)
	wantAppends := 0
	if mode.appendFirst {
		wantAppends = 1
	}
	assert.Equal(t, wantAppends, appends)
	assert.Zero(t, debits)
	if mode.committed {
		assert.Equal(t, http.StatusOK, response.StatusCode)
		assert.Equal(t, "text/event-stream", response.Header.Get("Content-Type"))
		if mode.partialBody == "" {
			assert.Contains(t, rec.Body.String(), "partial output")
		} else {
			assert.Contains(t, rec.Body.String(), "response.created")
		}
		assert.Equal(t, 1, strings.Count(rec.Body.String(), "event: response.failed"))
		assert.Equal(t, "conversation_outcome_unknown", code)
		assert.NotContains(t, rec.Body.String(), "response.completed")
		return
	}
	assert.Equal(t, http.StatusBadGateway, response.StatusCode)
	assert.Equal(t, []string{"false"}, response.Header.Values("X-Should-Retry"))
	assert.Equal(t, "application/json", response.Header.Get("Content-Type"))
	assert.Equal(t, "conversation_outcome_unknown", code)
	assert.NotContains(t, rec.Body.String(), "resp_interrupted")
}

func TestResponsesConversation_LargeCompletedTurnSettlesOnce(t *testing.T) {
	const part = `{"type":"output_text","text":"complete","annotations":[]}`
	var fields strings.Builder
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&fields, `"field%d":{"description":"%s"},`, i, strings.Repeat("x", 3000))
	}
	schema := `"text":{"format":{"schema":{"properties":{` + fields.String() + `"last":{"type":"string"}}}}},`
	for _, tc := range []struct {
		name, extra string
		count       int
	}{
		{"parts", "", 20001},
		{"schema", schema, 1},
	} {
		parts := strings.Repeat(part+",", tc.count-1) + part
		response := `{"id":"resp_large","object":"response",` + tc.extra + `"status":"completed","output":[{"type":"message","role":"assistant","content":[` + parts + `]}],"usage":{"input_tokens":128,"output_tokens":9}}`
		require.True(t, jsonpath.ValidBytes([]byte(response)))
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream_%t", tc.name, stream), func(t *testing.T) {
				payload := response
				if stream {
					payload = "event: response.completed\ndata: " + `{"type":"response.completed","response":` + response + "}\n\n"
				}
				fixture := &conversationOutcomeFixture{t: t, stream: stream, mode: conversationOutcomeCase{
					conversation: true, accepted: true, cleanEOF: true, appendFirst: true, partialBody: payload,
				}}
				server := httptest.NewServer(http.HandlerFunc(fixture.serve))
				defer server.Close()
				repo := &capturingBillingRepo{}
				svc := proxy.WithDeps(openAIChatService(openai.NewClient("fixture-only", server.URL)), proxy.Deps{
					Telemetry: proxy.TelemetryDeps{Billing: billing.NewService(repo)},
				})
				body := fmt.Sprintf(`{"model":"gpt-5.6-luna","stream":%t,"input":"one logical turn","conversation":"conv_outcome_fixture"}`, stream)
				req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader(body))
				rec := httptest.NewRecorder()
				err := svc.ProxyOpenAIResponses(proxyContextWithExternalID(t, "large-completion"), []byte(body), rec, req)
				calls, appends := fixture.counts()
				require.Equal(t, 1, calls)
				require.Equal(t, 1, appends)
				require.NoError(t, err)
				require.Len(t, repo.recordedDebits(), 1)
				require.Equal(t, tc.count, strings.Count(rec.Body.String(), part))
				if tc.extra != "" {
					require.Contains(t, rec.Body.String(), `"field399"`)
				}
			})
		}
	}
}
