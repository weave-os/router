package proxy

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// conversationLedgerProvider models appending input on successful completion.
// Its first empty completion still commits a turn. The second answer would
// hide a duplicate append from the caller.
type conversationLedgerProvider struct {
	t      *testing.T
	stream bool
	first  string
	calls  int
	ledger []string
	ref    string
}

func (p *conversationLedgerProvider) SupportsSubscriptions() bool { return false }

func (p *conversationLedgerProvider) Proxy(_ context.Context, _ router.Decision, req providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	p.t.Helper()
	p.calls++
	require.Equal(p.t, providers.EndpointResponses, req.Endpoint)
	ref := gjson.GetBytes(req.Body, "conversation")
	if ref.IsObject() {
		ref = ref.Get("id")
	}
	require.Equal(p.t, p.ref, ref.String())
	if p.calls == 1 && (p.first == "rejected" || p.first == "rejected_then_empty") {
		return &providers.UpstreamErrorResponse{Status: http.StatusServiceUnavailable, Body: []byte(`{"error":{"message":"temporarily unavailable"}}`)}
	}
	status := "completed"
	output := `[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]`
	if (p.calls == 1 && p.first != "healthy") || (p.calls == 2 && p.first == "rejected_then_empty") {
		output = "[]"
	}
	if p.calls == 1 && p.first == "incomplete" {
		status = "incomplete"
	}
	if p.ref != "" && status == "completed" {
		p.ledger = append(p.ledger, gjson.GetBytes(req.Body, "input").String())
	}
	response := fmt.Sprintf(`{"id":"resp_%d","object":"response","status":%q,"output":%s,"usage":{"input_tokens":3,"output_tokens":0}}`, p.calls, status, output)
	if p.stream {
		w.Header().Set("Content-Type", "text/event-stream")
		_, err := fmt.Fprintf(w, "data: {\"type\":\"response.%s\",\"response\":%s}\n\n", status, response)
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	_, err := io.WriteString(w, response)
	return err
}

func (*conversationLedgerProvider) Passthrough(context.Context, providers.PreparedRequest, http.ResponseWriter, *http.Request) error {
	return providers.ErrNotImplemented
}

func TestProxyOpenAIResponses_ConversationCompletionReplay(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, tc := range []struct {
			name, conversation, ref, first string
			calls, appends                 int
		}{
			{"completed_string", `,"conversation":"conv_fixture"`, "conv_fixture", "empty", 1, 1},
			{"completed_object", `,"conversation":{"id":"conv_fixture"}`, "conv_fixture", "empty", 1, 1},
			{"healthy", `,"conversation":"conv_fixture"`, "conv_fixture", "healthy", 1, 1},
			{"explicit_rejection", `,"conversation":"conv_fixture"`, "conv_fixture", "rejected", 2, 1},
			{"rejection_then_completion", `,"conversation":"conv_fixture"`, "conv_fixture", "rejected_then_empty", 2, 1},
			{"incomplete", `,"conversation":"conv_fixture"`, "conv_fixture", "incomplete", 2, 1},
			{"stateless", "", "", "empty", 2, 0},
			{"null", `,"conversation":null`, "", "empty", 2, 0},
		} {
			t.Run(fmt.Sprintf("stream_%t/%s", stream, tc.name), func(t *testing.T) {
				p := &conversationLedgerProvider{t: t, stream: stream, ref: tc.ref, first: tc.first}
				svc := withHMMPorts(NewService(
					staticRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-luna", Reason: "test"}},
					dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: p}),
					nil, nil, false, providers.ProviderOpenAI, "gpt-5.6-sol", nil))
				svc.engine.SetRetrySleep(noopSleep)
				body := fmt.Sprintf(`{"model":"gpt-5.6-luna","stream":%t,"input":"hello"%s}`, stream, tc.conversation)
				req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader(body))
				rec := httptest.NewRecorder()
				err := svc.ProxyOpenAIResponses(req.Context(), []byte(body), rec, req)
				t.Logf("provider_calls=%d conversation_appends=%d http_status=%d", p.calls, len(p.ledger), rec.Code)
				require.NoError(t, err)
				assert.Equal(t, tc.calls, p.calls)
				assert.Len(t, p.ledger, tc.appends)
				for _, input := range p.ledger {
					assert.Equal(t, "hello", input)
				}
				assert.Equal(t, http.StatusOK, rec.Code)
				response := conversationReplayTerminal(t, stream, rec.Body.String())
				assert.Equal(t, fmt.Sprintf("resp_%d", tc.calls), response.Get("id").Str)
				assert.Equal(t, "completed", response.Get("status").Str)
				assert.Equal(t, int64(3), response.Get("usage.input_tokens").Int())
				if tc.ref != "" && (tc.first == "empty" || tc.first == "rejected_then_empty") {
					assert.Equal(t, "[]", response.Get("output").Raw)
				} else {
					assert.Equal(t, "ok", response.Get("output.0.content.0.text").Str)
				}
			})
		}
	}
}

func conversationReplayTerminal(t *testing.T, stream bool, wire string) gjson.Result {
	t.Helper()
	if !stream {
		return gjson.Parse(wire)
	}
	require.Equal(t, 1, strings.Count(wire, `"type":"response.completed"`))
	for _, line := range strings.Split(wire, "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok && gjson.Get(data, "type").Str == "response.completed" {
			return gjson.Get(data, "response")
		}
	}
	t.Fatal("missing Responses completion event")
	return gjson.Result{}
}
