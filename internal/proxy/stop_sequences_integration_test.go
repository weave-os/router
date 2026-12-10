package proxy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/openai"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/translate"
)

func TestProxyMessages_StopSequencesOpenAIChat(t *testing.T) {
	var (
		mu         sync.Mutex
		seenBodies []string
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		seenBodies = append(seenBodies, string(raw))
		mu.Unlock()

		if gjson.GetBytes(raw, "stream").Bool() {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			for _, chunk := range []string{
				`data: {"id":"c1","object":"chat.completion.chunk","model":"gpt-4.1","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Remember STOPHERE"},"finish_reason":null}]}` + "\n\n",
				`data: {"id":"c1","object":"chat.completion.chunk","model":"gpt-4.1","choices":[{"index":0,"delta":{"content":"one two ST"},"finish_reason":null}]}` + "\n\n",
				`data: {"id":"c1","object":"chat.completion.chunk","model":"gpt-4.1","choices":[{"index":0,"delta":{"content":"OPHERE three four"},"finish_reason":null}]}` + "\n\n",
				`data: {"id":"c1","object":"chat.completion.chunk","model":"gpt-4.1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":12}}` + "\n\n",
				"data: [DONE]\n\n",
			} {
				_, _ = w.Write([]byte(chunk))
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"c2","object":"chat.completion","model":"gpt-4.1","choices":[{"index":0,"message":{"role":"assistant","reasoning_content":"Remember STOPHERE","content":"one two STOPHERE three four"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":12}}`))
	}))
	defer upstream.Close()

	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-4.1"}},
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderOpenAI: openai.NewClient("test-key", upstream.URL),
		}),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderOpenAI: {}})

	plainBody := `{"model":"gpt-4.1","stream":false,"max_tokens":128,"stop_sequences":["STOPHERE"],"messages":[{"role":"user","content":"write line"}]}`
	plainRec := httptest.NewRecorder()
	plainReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(context.Background(), []byte(plainBody), plainRec, plainReq))
	assert.Equal(t, http.StatusOK, plainRec.Code)
	assert.Equal(t, "stop_sequence", gjson.GetBytes(plainRec.Body.Bytes(), "stop_reason").String())
	assert.Equal(t, "STOPHERE", gjson.GetBytes(plainRec.Body.Bytes(), "stop_sequence").String())
	assert.Equal(t, "Remember STOPHERE", gjson.GetBytes(plainRec.Body.Bytes(), "content.0.thinking").String())
	assert.Equal(t, "one two ", gjson.GetBytes(plainRec.Body.Bytes(), "content.1.text").String())

	streamBody := `{"model":"gpt-4.1","stream":true,"max_tokens":128,"stop_sequences":["STOPHERE"],"messages":[{"role":"user","content":"write line"}]}`
	streamRec := httptest.NewRecorder()
	streamReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(context.Background(), []byte(streamBody), streamRec, streamReq))
	assert.Equal(t, http.StatusOK, streamRec.Code)
	assert.Contains(t, streamRec.Body.String(), `"thinking":"Remember STOPHERE"`)
	assert.Contains(t, streamRec.Body.String(), `"text":"one two "`)
	assert.NotContains(t, streamRec.Body.String(), "three four")
	assert.Contains(t, streamRec.Body.String(), `"stop_reason":"stop_sequence"`)
	assert.Contains(t, streamRec.Body.String(), `"stop_sequence":"STOPHERE"`)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, seenBodies, 2)
	for _, body := range seenBodies {
		assert.False(t, gjson.Get(body, "stop").Exists(), "upstream chat request must not carry stop")
	}
}

func TestProxyMessages_StopSequencesOpenAIResponses(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		for _, ev := range []string{
			`data: {"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}` + "\n\n",
			`data: {"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"Thinking STOPHERE"}` + "\n\n",
			`data: {"type":"response.output_item.done","output_index":0,"item":{"id":"rs_1","type":"reasoning","summary":[{"type":"summary_text","text":"Thinking STOPHERE"}]}}` + "\n\n",
			`data: {"type":"response.output_text.delta","output_index":1,"delta":"one two ST"}` + "\n\n",
			`data: {"type":"response.output_text.delta","output_index":1,"delta":"OPHERE three four"}` + "\n\n",
			`data: {"type":"response.output_item.done","output_index":1,"item":{"id":"msg_1","type":"message","content":[{"type":"output_text","text":"one two STOPHERE three four"}]}}` + "\n\n",
			`data: {"type":"response.output_item.added","output_index":2,"item":{"id":"fc_after","type":"function_call","call_id":"call_after","name":"ping"}}` + "\n\n",
			`data: {"type":"response.function_call_arguments.delta","output_index":2,"delta":"{\"secret\":\"discarded\"}"}` + "\n\n",
			`data: {"type":"response.output_item.done","output_index":2,"item":{"id":"fc_after","type":"function_call","call_id":"call_after","name":"ping","arguments":"{\"secret\":\"discarded\"}"}}` + "\n\n",
			`data: {"type":"response.completed","response":{"id":"resp_1","model":"gpt-5.4-mini","status":"completed","output":[{"id":"msg_1","type":"message","content":[{"type":"output_text","text":"one two STOPHERE three four"}]},{"id":"fc_after","type":"function_call","call_id":"call_after","name":"ping","arguments":"{\"secret\":\"discarded\"}"}],"usage":{"input_tokens":11,"output_tokens":14}}}` + "\n\n",
		} {
			_, _ = w.Write([]byte(ev))
		}
	}))
	defer upstream.Close()

	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.4-mini"}},
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderOpenAI: openai.NewClient("test-key", upstream.URL),
		}),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderOpenAI: {}})

	body := `{"model":"gpt-5.4-mini","stream":true,"max_tokens":128,"stop_sequences":["STOPHERE"],"tools":[{"name":"ping","description":"ping","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"write line"}]}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(context.Background(), []byte(body), rec, req))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"thinking":"Thinking STOPHERE"`)
	assert.Contains(t, rec.Body.String(), `"text":"one two "`)
	assert.NotContains(t, rec.Body.String(), "three four")
	assert.NotContains(t, rec.Body.String(), `"type":"tool_use"`)
	assert.NotContains(t, rec.Body.String(), "discarded")
	assert.Contains(t, rec.Body.String(), `"stop_reason":"stop_sequence"`)
	assert.Contains(t, rec.Body.String(), `"stop_sequence":"STOPHERE"`)
}

func TestProxyMessages_StopSequencesOverLimitReturnsBadRequest(t *testing.T) {
	upstreamCalled := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalled = true
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()

	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-4.1"}},
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderOpenAI: openai.NewClient("test-key", upstream.URL),
		}),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderOpenAI: {}})

	many := make([]string, 65)
	for i := range many {
		many[i] = fmt.Sprintf("STOP_%02d", i)
	}
	rawStops, err := json.Marshal(many)
	require.NoError(t, err)

	body := `{"model":"gpt-4.1","stream":false,"max_tokens":128,"stop_sequences":` + string(rawStops) + `,"messages":[{"role":"user","content":"hi"}]}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	err = svc.ProxyMessages(context.Background(), []byte(body), rec, req)
	require.ErrorIs(t, err, translate.ErrAnthropicStopSequencesInvalid)
	assert.False(t, upstreamCalled, "over-limit stop_sequences must be rejected before calling upstream")

	cls, ok := proxy.ClassifyDispatchError(err)
	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorAnthropicStopSequencesInvalid, cls.Kind)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.True(t, cls.Kind.IsClientError())
	assert.Contains(t, cls.Message, "invalid Anthropic stop_sequences")
	assert.NotContains(t, cls.Message, "parse request:")
}
