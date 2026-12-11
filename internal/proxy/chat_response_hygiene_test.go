package proxy_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/openaicompat"
	"weave-os/router/internal/router"
)

func TestProxyOpenAIChatCompletion_StreamResponseHygieneEndToEnd(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Fireworks-Conversation-Options", "reasoning_effort=max")
		w.Header().Set("Fireworks-Prompt-Tokens", "201")
		w.Header().Set("X-RateLimit-Remaining-Requests", "42")
		w.Header().Set("X-OpenRouter-Provider", "subprovider-x")
		w.Header().Set("X-Request-Id", "req-e2e-1")
		w.WriteHeader(http.StatusOK)

		chunks := []string{
			`data: {"id":"gen-e2e","object":"chat.completion.chunk","model":"upstream/deepseek-v4-pro-wire","choices":[{"index":0,"delta":{"content":"OK"},"finish_reason":null}]}` + "\n\n",
			`data: {"id":"gen-e2e","object":"chat.completion.chunk","model":"upstream/deepseek-v4-pro-wire","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n",
			`data: {"id":"gen-e2e","object":"chat.completion.chunk","model":"upstream/deepseek-v4-pro-wire","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":50,"total_tokens":150,"cost":0.0005,"cost_details":{"upstream_inference_cost":0.0005}}}` + "\n\n",
			"data: [DONE]\n\n",
		}
		flusher, _ := w.(http.Flusher)
		for _, c := range chunks {
			_, _ = io.WriteString(w, c)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer upstream.Close()

	client := openaicompat.NewClientWithModelIDMap("test-or-key", upstream.URL, map[string]string{
		"deepseek/deepseek-v4-pro": "upstream/deepseek-v4-pro-wire",
	})
	svc := makeProxyService(
		router.Decision{Provider: providers.ProviderOpenRouter, Model: "deepseek/deepseek-v4-pro", Reason: "test"},
		map[string]providers.Client{providers.ProviderOpenRouter: client},
	)

	body := `{"model":"deepseek/deepseek-v4-pro","stream":true,"messages":[{"role":"user","content":"Reply OK"}]}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(body))

	err := svc.ProxyOpenAIChatCompletion(context.Background(), []byte(body), rec, req)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, rec.Code)

	assert.Empty(t, rec.Header().Values("Fireworks-Conversation-Options"))
	assert.Empty(t, rec.Header().Values("Fireworks-Prompt-Tokens"))
	assert.Empty(t, rec.Header().Values("X-Ratelimit-Remaining-Requests"))
	assert.Empty(t, rec.Header().Values("X-Openrouter-Provider"))
	assert.Equal(t, "req-e2e-1", rec.Header().Get("X-Request-Id"))
	assert.Equal(t, "deepseek/deepseek-v4-pro", rec.Header().Get("X-Router-Model"))

	raw := rec.Body.String()
	assert.Contains(t, raw, "data: [DONE]\n\n")
	assert.NotContains(t, raw, "upstream/deepseek-v4-pro-wire")

	var payloads []string
	for _, block := range strings.Split(raw, "\n\n") {
		for _, line := range strings.Split(block, "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			p := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if p == "" || p == "[DONE]" {
				continue
			}
			payloads = append(payloads, p)
		}
	}
	require.Len(t, payloads, 3, "body=%s", raw)

	for _, p := range payloads {
		assert.Equal(t, "deepseek/deepseek-v4-pro", gjson.Get(p, "model").String())
	}
	assert.Equal(t, gjson.Null, gjson.Get(payloads[0], "choices.0.finish_reason").Type)
	assert.Equal(t, "stop", gjson.Get(payloads[1], "choices.0.finish_reason").String())
	assert.Equal(t, gjson.Null, gjson.Get(payloads[2], "choices.0.finish_reason").Type)
	assert.Equal(t, int64(100), gjson.Get(payloads[2], "usage.prompt_tokens").Int())
	assert.Equal(t, int64(50), gjson.Get(payloads[2], "usage.completion_tokens").Int())
	assert.False(t, gjson.Get(payloads[2], "usage.cost").Exists())
	assert.False(t, gjson.Get(payloads[2], "usage.cost_details").Exists())
}
