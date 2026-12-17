package proxy_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/anthropic"
	"weave-os/router/internal/providers/openaicompat"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/telemetry/turnrecord"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func waitTelemetryRow(t *testing.T, tel *captureTelemetry) turnrecord.InsertTelemetryParams {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		tel.mu.Lock()
		if len(tel.rows) > 0 {
			row := tel.rows[len(tel.rows)-1]
			tel.mu.Unlock()
			return row
		}
		tel.mu.Unlock()
		select {
		case <-tel.notify:
		case <-deadline:
			t.Fatal("timed out waiting for telemetry row")
		}
	}
}

func TestCrossFamilyFailover_ChatCompletions_AnthropicToOpenAICompat(t *testing.T) {
	var (
		mu            sync.Mutex
		anthropicHits int
		openAIHits    int
		openAIReqBody []byte
		openAIReqPath string
	)

	anthropicUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		anthropicHits++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"overloaded"}}`))
	}))
	defer anthropicUpstream.Close()

	openAIUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		openAIHits++
		openAIReqBody = body
		openAIReqPath = r.URL.Path
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
			"id":"chatcmpl-fallback-1",
			"object":"chat.completion",
			"created":1700000000,
			"model":"claude-sonnet-4-6",
			"choices":[{"index":0,"message":{"role":"assistant","content":"hello from fallback"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":120,"completion_tokens":45,"total_tokens":165}
		}`))
	}))
	defer openAIUpstream.Close()

	store := newFakePinStore()
	tel := newCaptureTelemetry()
	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{
			Provider: providers.ProviderConcentrateAnthropic,
			Model:    "claude-sonnet-4-6",
		}},
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderConcentrateAnthropic: anthropic.NewClient("anthropic-primary-key", anthropicUpstream.URL),
			providers.ProviderConcentrate:          openaicompat.NewClient("openaicompat-fallback-key", openAIUpstream.URL),
		}),
		nil, store, false, providers.ProviderAnthropic, "claude-haiku-4-5", tel), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{
			providers.ProviderConcentrateAnthropic: {},
			providers.ProviderConcentrate:          {},
		})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
	reqBody := []byte(`{"model":"claude-sonnet-4-6","stream":false,"messages":[{"role":"user","content":"ping"}]}`)

	err := svc.ProxyOpenAIChatCompletion(authedCtx("11111111-1111-1111-1111-111111111111"), reqBody, rec, req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code)

	mu.Lock()
	assert.Equal(t, 1, anthropicHits, "primary concentrate_anthropic binding tried once")
	assert.Equal(t, 1, openAIHits, "fallback concentrate OpenAI-compat binding tried once")
	assert.True(t, strings.HasSuffix(openAIReqPath, "/chat/completions"), "fallback sent to OpenAI chat completions path, got %q", openAIReqPath)
	assert.Equal(t, "user", gjson.GetBytes(openAIReqBody, "messages.0.role").String())
	mu.Unlock()

	assert.Equal(t, providers.ProviderConcentrate, rec.Result().Header.Get(requestcontext.HeaderRouterProvider))
	assert.Equal(t, "hello from fallback", gjson.GetBytes(rec.Body.Bytes(), "choices.0.message.content").String(),
		"response content must be preserved across Anthropic -> OpenAI-compat failover")

	row := waitTelemetryRow(t, tel)
	assert.Equal(t, providers.ProviderConcentrate, row.DecisionProvider)
	assert.Equal(t, int32(120), row.InputTokens, "prompt_tokens must be extracted and billed on OpenAI-compat fallback")
	assert.Equal(t, int32(45), row.OutputTokens, "completion_tokens must be extracted and billed on OpenAI-compat fallback")
	assert.Greater(t, row.ActualInputCostUSD, 0.0, "winning fallback input cost must be non-zero")
	assert.Greater(t, row.ActualOutputCostUSD, 0.0, "winning fallback output cost must be non-zero")
}

func TestCrossFamilyFailover_Messages_AnthropicToOpenAICompat(t *testing.T) {
	var (
		mu            sync.Mutex
		anthropicHits int
		openAIHits    int
	)

	anthropicUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		anthropicHits++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"overloaded"}}`))
	}))
	defer anthropicUpstream.Close()

	openAIUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		openAIHits++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
			"id":"chatcmpl-fallback-2",
			"object":"chat.completion",
			"created":1700000000,
			"model":"claude-sonnet-4-6",
			"choices":[{"index":0,"message":{"role":"assistant","content":"hello from fallback"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":120,"completion_tokens":45,"total_tokens":165}
		}`))
	}))
	defer openAIUpstream.Close()

	store := newFakePinStore()
	tel := newCaptureTelemetry()
	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{
			Provider: providers.ProviderConcentrateAnthropic,
			Model:    "claude-sonnet-4-6",
		}},
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderConcentrateAnthropic: anthropic.NewClient("anthropic-primary-key", anthropicUpstream.URL),
			providers.ProviderConcentrate:          openaicompat.NewClient("openaicompat-fallback-key", openAIUpstream.URL),
		}),
		nil, store, false, providers.ProviderAnthropic, "claude-haiku-4-5", tel), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{
			providers.ProviderConcentrateAnthropic: {},
			providers.ProviderConcentrate:          {},
		})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	reqBody := []byte(`{"model":"claude-sonnet-4-6","max_tokens":64,"stream":false,"messages":[{"role":"user","content":"ping"}]}`)

	err := svc.ProxyMessages(authedCtx("11111111-1111-1111-1111-111111111111"), reqBody, rec, req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code)

	mu.Lock()
	assert.Equal(t, 1, anthropicHits, "primary concentrate_anthropic binding tried once")
	assert.Equal(t, 1, openAIHits, "fallback concentrate OpenAI-compat binding tried once")
	mu.Unlock()

	assert.Equal(t, providers.ProviderConcentrate, rec.Result().Header.Get(requestcontext.HeaderRouterProvider))
	assert.Equal(t, "message", gjson.GetBytes(rec.Body.Bytes(), "type").String(),
		"fallback OpenAI-compat response must be translated back to Anthropic Messages format")
	assert.Equal(t, "hello from fallback", gjson.GetBytes(rec.Body.Bytes(), "content.0.text").String(),
		"fallback text content must be translated into Anthropic content[0].text")

	row := waitTelemetryRow(t, tel)
	assert.Equal(t, providers.ProviderConcentrate, row.DecisionProvider)
	assert.Equal(t, int32(120), row.InputTokens, "prompt_tokens must be extracted and billed on OpenAI-compat fallback")
	assert.Equal(t, int32(45), row.OutputTokens, "completion_tokens must be extracted and billed on OpenAI-compat fallback")
	assert.Greater(t, row.ActualInputCostUSD, 0.0, "winning fallback input cost must be non-zero")
	assert.Greater(t, row.ActualOutputCostUSD, 0.0, "winning fallback output cost must be non-zero")
}
