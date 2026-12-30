package proxy_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/sse"
	"weave-os/router/internal/translate"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestProxyResponsesPreservesFilteredTerminal(t *testing.T) {
	paths := []struct{ wire, provider, model string }{
		{"chat", providers.ProviderOpenRouter, capChatModel},
		{"gemini", providers.ProviderGoogle, capGeminiModel},
	}
	outcomes := []struct{ name, chatReason, geminiReason, detail string }{
		{"filtered", "content_filter", "SAFETY", "content_filter"},
		{"capped", "length", "MAX_TOKENS", "max_output_tokens"},
		{"completed", "stop", "STOP", ""},
	}
	for _, path := range paths {
		for _, stream := range []bool{false, true} {
			for _, outcome := range outcomes {
				t.Run(fmt.Sprintf("%s/stream=%t/%s", path.wire, stream, outcome.name), func(t *testing.T) {
					contentType := "application/json"
					if stream {
						contentType = "text/event-stream"
					}
					wire := capWireResponse(path.wire, stream, false)
					if path.wire == "chat" {
						wire = strings.Replace(wire, `"finish_reason":"stop"`, fmt.Sprintf(`"finish_reason":%q`, outcome.chatReason), 1)
					} else {
						wire = strings.Replace(wire, `"finishReason":"STOP"`, fmt.Sprintf(`"finishReason":%q`, outcome.geminiReason), 1)
					}
					calls := 0
					provider := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
						calls++
						w.Header().Set("Content-Type", contentType)
						w.WriteHeader(http.StatusOK)
						_, _ = w.Write([]byte(wire))
					}}
					store := newFakePinStore()
					svc := proxy.WithStrategyPorts(proxy.NewService(&fakeRouter{decision: router.Decision{Provider: path.provider, Model: path.model, Reason: "fresh"}},
						dispatch.NewClients(map[string]providers.Client{path.provider: provider}), nil, store, false, path.provider, path.model, nil), hmm.ServingPorts()).
						WithIngress(responsesBroadFormats(true))
					rec := httptest.NewRecorder()
					body := []byte(fmt.Sprintf(`{"model":"auto","stream":%t,"input":"Summarize the document"}`, stream))
					req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)
					require.NoError(t, svc.ProxyOpenAIResponses(authedCtx(uuid.NewString()), body, rec, req))
					require.Equal(t, http.StatusOK, rec.Code)
					require.Equal(t, 1, calls)
					checkResponsesFilterTerminal(t, rec.Body.Bytes(), stream, outcome.detail)
					require.NotEmpty(t, store.usages)
					turn := store.usages[len(store.usages)-1]
					assert.Equal(t, path.model, turn.ServedModel)
					assert.Equal(t, 32000, turn.OutputTokens)
					assert.Equal(t, outcome.name == "capped", turn.OutputLimitReached)
				})
			}
		}
	}
}

func checkResponsesFilterTerminal(t *testing.T, body []byte, stream bool, detail string) {
	t.Helper()
	status := "completed"
	if detail != "" {
		status = "incomplete"
	}
	resp := gjson.ParseBytes(body)
	if stream {
		var terminals []gjson.Result
		for rest := body; len(rest) > 0; {
			frame, n := sse.SplitNext(rest)
			require.Positive(t, n, "expected a complete SSE frame")
			rest = rest[n:]
			_, data := sse.ParseJSONEvent(frame)
			event := gjson.ParseBytes(data)
			switch event.Get("type").Str {
			case "response.completed", "response.incomplete", "response.failed", "error":
				terminals = append(terminals, event)
				assert.Empty(t, rest, "terminal must be the last frame")
			}
		}
		require.Len(t, terminals, 1)
		assert.Equal(t, "response."+status, terminals[0].Get("type").Str)
		resp = terminals[0].Get("response")
	}
	assert.Equal(t, status, resp.Get("status").Str)
	assert.Equal(t, detail, resp.Get("incomplete_details.reason").Str)
	assert.Contains(t, resp.Get("output.0.content.0.text").Str, "answer")
	assert.EqualValues(t, 100, resp.Get("usage.input_tokens").Int())
	assert.EqualValues(t, 32000, resp.Get("usage.output_tokens").Int())

	_, err := translate.ParseEscalationResponse(body, translate.EscalationResponseResponses)
	if detail == "" {
		assert.NoError(t, err)
	} else {
		assert.Error(t, err, "incomplete output must not enter escalation history as a completed answer")
	}
}
