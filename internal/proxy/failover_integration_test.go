package proxy_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/anthropic"
	"weave-os/router/internal/providers/openai"
	"weave-os/router/internal/providers/openaicompat"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/sessionpin"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type observedResponseWriter struct {
	header  http.Header
	body    bytes.Buffer
	mu      sync.Mutex
	flushed chan struct{}
	once    sync.Once
}

func newObservedResponseWriter() *observedResponseWriter {
	return &observedResponseWriter{
		header:  make(http.Header),
		flushed: make(chan struct{}),
	}
}

func (w *observedResponseWriter) Header() http.Header {
	return w.header
}

func (w *observedResponseWriter) WriteHeader(int) {}

func (w *observedResponseWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.body.Write(p)
}

func (w *observedResponseWriter) Flush() {
	w.once.Do(func() {
		close(w.flushed)
	})
}

func (w *observedResponseWriter) BodyString() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.body.String()
}

// TestProxyMessages_FireworksFailureFallbackToOpenRouter wires the real
// dispatch + translator + openaicompat clients against stub upstreams
// and asserts that:
//   - On Fireworks 503, the dispatch falls over to OpenRouter cleanly.
//   - The client receives a valid Anthropic SSE stream (the failover is
//     invisible at the wire-format layer).
//   - The x-router-fallback-from header surfaces the primary.
//   - The OpenRouter request body has the OpenRouter-specific gates that
//     Prepare* would only emit when opts.TargetProvider = openrouter
//     (provider hint, reasoning: {enabled:false}) — proves per-attempt
//     prep rebuild is wired correctly.
func TestProxyMessages_FireworksFailureFallbackToOpenRouter(t *testing.T) {
	var (
		mu                     sync.Mutex
		openRouterReceivedBody []byte
		fireworksRequestCount  int
		openRouterRequestCount int
	)

	fireworks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		fireworksRequestCount++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"fireworks edge unavailable"}}`))
	}))
	defer fireworks.Close()

	openrouter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		openRouterReceivedBody = body
		openRouterRequestCount++
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		// Minimal OpenAI SSE response: one chunk with text + stop.
		chunks := []string{
			`data: {"id":"or-1","object":"chat.completion.chunk","created":1,"model":"deepseek/deepseek-v4-pro","choices":[{"index":0,"delta":{"role":"assistant","content":"hi"},"finish_reason":null}]}` + "\n\n",
			`data: {"id":"or-1","object":"chat.completion.chunk","created":1,"model":"deepseek/deepseek-v4-pro","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":1}}` + "\n\n",
			"data: [DONE]\n\n",
		}
		for _, c := range chunks {
			_, _ = w.Write([]byte(c))
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer openrouter.Close()

	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: "fireworks", Model: "deepseek/deepseek-v4-pro"}},
		dispatch.NewClients(map[string]providers.Client{
			"fireworks":  openaicompat.NewClient("test-fw-key", fireworks.URL),
			"openrouter": openaicompat.NewClient("test-or-key", openrouter.URL),
		}),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{
			"fireworks":  {},
			"openrouter": {},
		})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	body := []byte(`{"model":"deepseek/deepseek-v4-pro","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	err := svc.ProxyMessages(context.Background(), body, rec, req)
	require.NoError(t, err, "ProxyMessages should succeed after failover to OpenRouter")

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, fireworksRequestCount, "Fireworks called exactly once")
	assert.Equal(t, 1, openRouterRequestCount, "OpenRouter called exactly once (failover)")

	// Client sees valid Anthropic SSE.
	respBody := rec.Body.String()
	assert.Contains(t, respBody, "event: message_start", "Anthropic stream should start with message_start")
	assert.Contains(t, respBody, "event: message_stop", "Anthropic stream should end with message_stop")

	// Fallback headers surface the primary that failed.
	assert.Equal(t, "fireworks", rec.Header().Get(requestcontext.HeaderRouterFallbackFrom))
	assert.Equal(t, "1", rec.Header().Get(requestcontext.HeaderRouterFallbackAttempt))

	// Per-attempt prep verification: OpenRouter received a body that
	// includes the OpenRouter-only gates from emit_openai.go. Without the
	// per-attempt rebuild, the body would carry Fireworks-shape (no
	// provider hint, reasoning enabled by default).
	require.NotEmpty(t, openRouterReceivedBody, "OpenRouter should have received a request body")
	var got map[string]any
	require.NoError(t, json.Unmarshal(openRouterReceivedBody, &got))

	provider, ok := got["provider"].(map[string]any)
	require.True(t, ok, "OpenRouter request must carry the `provider` hint for deepseek/* (got: %s)", string(openRouterReceivedBody))
	order, _ := provider["order"].([]any)
	require.NotEmpty(t, order, "provider.order must be set")
	assert.Equal(t, "deepseek", order[0])

	reasoning, ok := got["reasoning"].(map[string]any)
	require.True(t, ok, "OpenRouter request must carry the `reasoning` hint for deepseek/*")
	assert.Equal(t, false, reasoning["enabled"], "reasoning.enabled must be false to avoid burning max_tokens on hidden thinking")
}

func TestProxyMessages_NoFailoverOnTrailingOpenRouterUsage(t *testing.T) {
	var fireworksCalls, openRouterCalls atomic.Int32
	fireworks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fireworksCalls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer fireworks.Close()
	openRouter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		openRouterCalls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"hello"}}]}

data: {"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2}}

data: {"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":7}}

data: [DONE]

`)
	}))
	defer openRouter.Close()
	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: "openrouter", Model: "deepseek/deepseek-v4-pro"}},
		dispatch.NewClients(map[string]providers.Client{
			"openrouter": openaicompat.NewClient("test-or-key", openRouter.URL),
			"fireworks":  openaicompat.NewClient("test-fw-key", fireworks.URL),
		}), nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{"openrouter": {}, "fireworks": {}})
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
	body := []byte(`{"model":"deepseek/deepseek-v4-pro","stream":true,"messages":[{"role":"user","content":"hello"}]}`)
	require.NoError(t, svc.ProxyMessages(t.Context(), body, rec, req))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, int32(1), openRouterCalls.Load())
	assert.Zero(t, fireworksCalls.Load())
	stream := rec.Body.String()
	assert.NotContains(t, stream, "event: error")
	assert.Equal(t, 1, strings.Count(stream, "event: message_stop\n"))
	_, delta, found := strings.Cut(stream, "event: message_delta\ndata: ")
	require.True(t, found)
	data, _, _ := strings.Cut(delta, "\n")
	assert.Contains(t, data, `"input_tokens":11`)
	assert.Contains(t, data, `"output_tokens":7`)
}

// TestProxyMessages_BothBindingsFail asserts the format-specific
// exhaustion renderer: when every binding returns an error, the
// Anthropic client sees the upstream error envelope translated to
// Anthropic shape via translate.OpenAIToAnthropicError, NOT the raw
// upstream JSON.
func TestProxyMessages_BothBindingsFail(t *testing.T) {
	fireworks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"fireworks down"}}`))
	}))
	defer fireworks.Close()

	openrouter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":{"message":"openrouter also down","type":"upstream_error"}}`))
	}))
	defer openrouter.Close()

	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: "fireworks", Model: "deepseek/deepseek-v4-pro"}},
		dispatch.NewClients(map[string]providers.Client{
			"fireworks":  openaicompat.NewClient("test-fw-key", fireworks.URL),
			"openrouter": openaicompat.NewClient("test-or-key", openrouter.URL),
		}),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{
			"fireworks":  {},
			"openrouter": {},
		})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	body := []byte(`{"model":"deepseek/deepseek-v4-pro","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	_ = svc.ProxyMessages(context.Background(), body, rec, req)

	assert.Equal(t, http.StatusBadGateway, rec.Code)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	assert.NotContains(t, rec.Body.String(), "✦ **Weave Router**")
	assert.NotContains(t, rec.Body.String(), "event: error")
	assert.Contains(t, rec.Body.String(), "openrouter also down")
}

// TestProxyMessages_SingleBindingPreservesEagerPrelude asserts that
// single-binding requests (every Anthropic-native model today) still
// fire translator.Prelude eagerly to the client writer — preserving
// main #220's TTFB win. The preludeBuffer is not engaged because
// resolveBindingsForDispatch returns a single-element slice.
func TestProxyMessages_SingleBindingPreservesEagerPrelude(t *testing.T) {
	// An Anthropic-shape upstream that emits SSE chunks. We don't assert
	// the chunks here; we assert that the response is committed (200) and
	// the client sees message_start before message_stop — i.e. the
	// translator's Prelude wasn't swallowed by an inadvertent buffer.
	anth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		// Minimal valid Anthropic-shape stream.
		for _, c := range []string{
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_x\",\"role\":\"assistant\",\"content\":[],\"model\":\"claude-haiku-4-5\"}}\n\n",
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n",
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n",
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}}\n\n",
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		} {
			_, _ = w.Write([]byte(c))
		}
	}))
	defer anth.Close()

	// claude-haiku-4-5 is single-binding (Anthropic only).
	svc := makeProxyService(
		router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5"},
		map[string]providers.Client{
			providers.ProviderAnthropic: &fakeProvider{
				proxyResponse: func(w http.ResponseWriter) {
					// Mirror the translator's expected SSE shape.
					w.Header().Set("Content-Type", "text/event-stream")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_x\",\"role\":\"assistant\",\"content\":[],\"model\":\"claude-haiku-4-5\"}}\n\n"))
					_, _ = w.Write([]byte("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
				},
			},
		},
	).WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	body := []byte(`{"model":"claude-haiku-4-5","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	require.NoError(t, svc.ProxyMessages(context.Background(), body, rec, req))
	assert.Equal(t, http.StatusOK, rec.Code)
	respBody := rec.Body.String()
	assert.Contains(t, respBody, "message_start")
	assert.Contains(t, respBody, "message_stop")
	// No fallback header for single-binding requests.
	assert.Empty(t, rec.Header().Get(requestcontext.HeaderRouterFallbackFrom))
}

func TestProxyMessages_RoutingMarkerWaitsForProviderOutput(t *testing.T) {
	providerStarted := make(chan struct{})
	releaseProvider := make(chan struct{})
	defer func() {
		select {
		case <-releaseProvider:
		default:
			close(releaseProvider)
		}
	}()
	svc := makeProxyService(
		router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5"},
		map[string]providers.Client{
			providers.ProviderAnthropic: &fakeProvider{
				proxyResponse: func(w http.ResponseWriter) {
					close(providerStarted)
					<-releaseProvider
					_, _ = w.Write([]byte("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
				},
			},
		},
	).WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}})

	writer := newObservedResponseWriter()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	req.Header.Set("User-Agent", "claude-cli/2.1.302 (external, cli)")
	body := []byte(`{"model":"claude-haiku-4-5","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	done := make(chan error, 1)
	go func() {
		done <- svc.ProxyMessages(context.Background(), body, writer, req)
	}()

	select {
	case <-providerStarted:
	case <-time.After(time.Second):
		t.Fatal("provider was not dispatched")
	}
	select {
	case <-writer.flushed:
		t.Fatal("routing marker committed HTTP 200 before provider output")
	case <-time.After(50 * time.Millisecond):
	}
	assert.Empty(t, writer.BodyString())

	close(releaseProvider)
	require.NoError(t, <-done)
	assert.Contains(t, writer.BodyString(), "✦ **Weave Router**")
}

// TestProxyMessages_SingleBindingStreamingPreCommitError asserts that an
// upstream failure before provider output remains an HTTP error. Claude Code
// can otherwise treat a marker-only 200 stream as a successful turn.
func TestProxyMessages_SingleBindingStreamingPreCommitError(t *testing.T) {
	// Stub upstream OpenAI-compat provider that 503s on every request.
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"upstream unavailable","type":"upstream_error"}}`))
	}))
	defer stub.Close()

	// gpt-5 is single-binding to openai in catalog; route there from an
	// inbound Anthropic Messages request so the cross-format
	// AnthropicSSETranslator + Prelude path runs.
	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5"}},
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderOpenAI: openaicompat.NewClient("test-key", stub.URL),
		}),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderOpenAI: {}}).
		WithRetrySleep(noRetrySleep)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	body := []byte(`{"model":"gpt-5","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	_ = svc.ProxyMessages(context.Background(), body, rec, req)

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))

	respBody := rec.Body.String()
	assert.NotContains(t, respBody, "event: message_start")
	assert.NotContains(t, respBody, "✦ **Weave Router**")
	assert.Contains(t, respBody, "upstream unavailable", "translated upstream message reaches the client")
}

func TestProxyMessages_AnthropicSSEOverloadRetriesSameBinding(t *testing.T) {
	// A gateway keepalive comment or an Anthropic ping ahead of the overload
	// carries no content, so the attempt is still uncommitted and retried.
	for name, prelude := range map[string]string{
		"first event":     "",
		"after keepalive": ": keepalive\n\n",
		"after ping":      "event: ping\ndata: {\"type\":\"ping\"}\n\n",
	} {
		t.Run(name, func(t *testing.T) {
			var (
				mu    sync.Mutex
				calls int
			)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				calls++
				attempt := calls
				mu.Unlock()
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				if attempt == 1 {
					_, _ = io.WriteString(w, prelude)
					_, _ = io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\n")
					return
				}
				_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_recovered\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"model\":\"claude-haiku-4-5\",\"usage\":{\"input_tokens\":5,\"output_tokens\":0}}}\n\n")
				_, _ = io.WriteString(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
				_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"recovered\"}}\n\n")
				_, _ = io.WriteString(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
				_, _ = io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\n")
				_, _ = io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			}))
			defer upstream.Close()

			svc := proxy.WithStrategyPorts(proxy.NewService(
				&fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5"}},
				dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: anthropic.NewClient("test-key", upstream.URL)}),
				nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
				WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}}).
				WithRetrySleep(noRetrySleep)
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
			body := []byte(`{"model":"claude-haiku-4-5","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

			require.NoError(t, svc.ProxyMessages(context.Background(), body, rec, req))
			mu.Lock()
			assert.Equal(t, 2, calls, "the first HTTP 200 overload is retried on the sole Anthropic binding")
			mu.Unlock()
			assert.Equal(t, http.StatusOK, rec.Code)
			assert.Contains(t, rec.Body.String(), "recovered")
			assert.NotContains(t, rec.Body.String(), "overloaded_error", "the failed attempt must never commit bytes")
		})
	}
}

func TestProxyMessages_AnthropicSSEOverloadExhaustionRecords529(t *testing.T) {
	var (
		mu    sync.Mutex
		calls int
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\n")
	}))
	defer upstream.Close()

	telemetry := newCaptureTelemetry()
	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: anthropic.NewClient("test-key", upstream.URL)}),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", telemetry), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}}).
		WithRetrySleep(noRetrySleep)
	ctx := context.WithValue(context.Background(), requestcontext.InstallationIDContextKey{}, "11111111-1111-1111-1111-111111111111")
	ctx = context.WithValue(ctx, requestcontext.ExternalIDContextKey{}, "org-test")
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	body := []byte(`{"model":"claude-haiku-4-5","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	err := svc.ProxyMessages(ctx, body, rec, req)

	var upstreamErr *providers.UpstreamErrorResponse
	require.ErrorAs(t, err, &upstreamErr, "exhaustion must remain an error so router.call records is_error")
	assert.Equal(t, 529, upstreamErr.Status)
	mu.Lock()
	assert.Equal(t, 3, calls, "initial attempt plus two same-binding retries")
	mu.Unlock()
	assert.Equal(t, 529, rec.Code)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	assert.NotContains(t, rec.Body.String(), "event: message_start")
	assert.NotContains(t, rec.Body.String(), "event: error")
	assert.Contains(t, rec.Body.String(), "overloaded_error")
	row := telemetry.firstRow(t)
	assert.Equal(t, int32(529), row.UpstreamStatusCode)
}

// TestProxyMessages_TwoConsecutiveOverloadExhaustionsDisableProvider drives
// two full turns exhausting on 529, asserts disabled_providers gains
// "anthropic" after the second, and the third turn excludes it from
// EnabledProviders.
func TestProxyMessages_TwoConsecutiveOverloadExhaustionsDisableProvider(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\n")
	}))
	defer upstream.Close()

	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider:      providers.ProviderAnthropic,
		Model:         "claude-haiku-4-5",
		Reason:        "fresh",
		PinnedUntil:   time.Now().Add(30 * time.Minute),
		FirstPinnedAt: time.Now().Add(-5 * time.Minute),
	}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", Reason: "fresh"}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: anthropic.NewClient("test-key", upstream.URL)}),
		nil, store, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}}).
		EditContinuityConfig(func(c *continuity.Config) { c.PlannerEnabled = false }).
		WithRetrySleep(noRetrySleep) // first-decision-wins: a pin hit serves straight through without scorer-vs-planner EV noise.

	ctx := authedCtx(uuid.New().String())
	body := []byte(`{"model":"claude-haiku-4-5","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	// Turn 1: exhausts on 529, one strike recorded, not yet disabled.
	rec1 := httptest.NewRecorder()
	req1 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	err1 := svc.ProxyMessages(ctx, body, rec1, req1)
	var upstreamErr *providers.UpstreamErrorResponse
	require.ErrorAs(t, err1, &upstreamErr)
	assert.Equal(t, 529, upstreamErr.Status)
	assert.Empty(t, store.disabledProviders, "one exhausted 529 must not yet disable the provider")

	// Turn 2: exhausts on 529 again — second consecutive strike disables
	// anthropic for the session and evicts the pin.
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	err2 := svc.ProxyMessages(ctx, body, rec2, req2)
	require.ErrorAs(t, err2, &upstreamErr)
	require.Contains(t, store.disabledProviders, providers.ProviderAnthropic,
		"second consecutive exhausted 529 must strike the provider out for the session")

	// Turn 3: pin was evicted, so this is a fresh scorer call. The
	// disabled provider must be excluded from EnabledProviders, proving
	// the exclusion reaches the scorer rather than just the pin row.
	rec3 := httptest.NewRecorder()
	req3 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	_ = svc.ProxyMessages(ctx, body, rec3, req3)
	require.NotNil(t, fr.capturedReq)
	_, stillEnabled := fr.capturedReq.EnabledProviders[providers.ProviderAnthropic]
	assert.False(t, stillEnabled, "anthropic must be excluded from EnabledProviders on the turn after being struck out")
}

// TestProxyMessages_BaselineOverloadExhaustionDoesNotDisableAnthropic
// asserts that a baseline-rescue Anthropic 529 (OSS primary 503 -> Anthropic
// failover) never disables Anthropic or evicts the unrelated OSS pin.
func TestProxyMessages_BaselineOverloadExhaustionDoesNotDisableAnthropic(t *testing.T) {
	ossUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"oss provider down"}}`))
	}))
	defer ossUpstream.Close()

	anthropicUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\n")
	}))
	defer anthropicUpstream.Close()

	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider:      providers.ProviderFireworks,
		Model:         "deepseek/deepseek-v4-pro",
		Reason:        "fresh",
		PinnedUntil:   time.Now().Add(30 * time.Minute),
		FirstPinnedAt: time.Now().Add(-5 * time.Minute),
	}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderFireworks, Model: "deepseek/deepseek-v4-pro", Reason: "fresh"}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderFireworks: openaicompat.NewClient("test-fw-key", ossUpstream.URL),
			providers.ProviderAnthropic: anthropic.NewClient("test-key", anthropicUpstream.URL),
		}),
		nil, store, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{
			providers.ProviderFireworks: {},
			providers.ProviderAnthropic: {},
		}).EditContinuityConfig(func(c *continuity.Config) { c.PlannerEnabled = false }).
		WithRetrySleep(noRetrySleep)

	ctx := authedCtx(uuid.New().String())
	// "model" resolves baselineFor to claude-haiku-4-5 (a known Anthropic
	// catalog model), so a retryable OSS exhaustion rescues onto Anthropic.
	body := []byte(`{"model":"claude-haiku-4-5","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	// Turn 1: OSS primary 503s (retryable), baseline rescues onto Anthropic,
	// which itself exhausts on 529. First Anthropic strike, not yet disabled.
	rec1 := httptest.NewRecorder()
	req1 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	err1 := svc.ProxyMessages(ctx, body, rec1, req1)
	require.Error(t, err1)
	assert.Empty(t, store.disabledProviders, "one baseline-rescue exhaustion must not yet disable anthropic")

	// Turn 2: same OSS-fails-then-Anthropic-529s sequence. Without the fix,
	// this would be the second consecutive Anthropic strike and disable it.
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	err2 := svc.ProxyMessages(ctx, body, rec2, req2)
	require.Error(t, err2)
	assert.Empty(t, store.disabledProviders,
		"anthropic must never be disabled for 529s hit only via baseline rescue of an unrelated OSS pin")
	assert.True(t, store.hasPin, "the OSS pin must not be evicted by a baseline-rescue overload strike")
	assert.Equal(t, "deepseek/deepseek-v4-pro", store.pin.Model, "the OSS pin's identity must be untouched")
}

func TestProxyMessages_ResponsesFailureBeforeOutputFallsBackToBaseline(t *testing.T) {
	var (
		mu          sync.Mutex
		openAICalls int
	)
	openAIUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		openAICalls++
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "event: response.failed\n"+
			`data: {"type":"response.failed","response":{"id":"r","status":"failed","error":{"code":"server_error","message":"request rejected before output"},"output":[]}}`+"\n\n")
	}))
	defer openAIUpstream.Close()

	baseline := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_baseline\",\"role\":\"assistant\",\"content\":[],\"model\":\"claude-opus-4-8\"}}\n\n")
		_, _ = io.WriteString(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
		_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"recovered\"}}\n\n")
		_, _ = io.WriteString(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
		_, _ = io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}}\n\n")
		_, _ = io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}}

	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.5", Reason: "test"}},
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderOpenAI:    openai.NewClient("test-key", openAIUpstream.URL),
			providers.ProviderAnthropic: baseline,
		}),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{
			providers.ProviderOpenAI:    {},
			providers.ProviderAnthropic: {},
		}).WithRetrySleep(noRetrySleep)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	body := []byte(`{"model":"claude-opus-4-8","stream":true,"tools":[{"name":"Read","input_schema":{"type":"object","properties":{"file_path":{"type":"string"}},"required":["file_path"]}}],"messages":[{"role":"user","content":"inspect this"}]}`)

	require.NoError(t, svc.ProxyMessages(context.Background(), body, rec, req))
	mu.Lock()
	assert.GreaterOrEqual(t, openAICalls, 1)
	mu.Unlock()
	require.Len(t, baseline.proxyBodies, 1, "pre-output Responses failure must retry on the requested Anthropic model")
	assert.Contains(t, rec.Body.String(), "recovered")
	assert.Contains(t, rec.Body.String(), "event: message_stop")
	assert.NotContains(t, rec.Body.String(), "event: error")
}

// A routed model with a larger window than the requested baseline can carry a
// prompt the baseline cannot; a pre-commit exhaustion on the routed model must
// not rescue onto a baseline that Anthropic would 400 as "prompt is too long".
func TestProxyMessages_BaselineFailoverSkipsBaselineOverContextWindow(t *testing.T) {
	openAIUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":{"message":"bad gateway"}}`))
	}))
	defer openAIUpstream.Close()

	baseline := &fakeProvider{}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.5", Reason: "test"}},
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderOpenAI:    openai.NewClient("test-key", openAIUpstream.URL),
			providers.ProviderAnthropic: baseline,
		}),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{
			providers.ProviderOpenAI:    {},
			providers.ProviderAnthropic: {},
		}).WithRetrySleep(noRetrySleep)

	// ~230K estimated tokens: fits gpt-5.5 (1.05M) but not claude-haiku-4-5 (200K).
	filler := strings.Repeat("tool output line ", 230_000*4/len("tool output line "))
	body := []byte(`{"model":"claude-haiku-4-5","stream":true,"messages":[{"role":"user","content":"` + filler + `"}]}`)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	err := svc.ProxyMessages(context.Background(), body, rec, req)
	require.Error(t, err, "the routed model's 502 surfaces when no baseline can fit the prompt")
	assert.Empty(t, baseline.proxyBodies, "baseline failover must not dispatch a prompt larger than the baseline's context window")
}

// sequencedClient is a providers.Client that returns a scripted result
// per call (and captures the prepared body each time) so a test can assert the
// router re-emitted a different body on retry.
type sequencedClient struct {
	mu        sync.Mutex
	bodies    [][]byte
	responses []func(w http.ResponseWriter) error
}

func (*sequencedClient) SupportsSubscriptions() bool { return true }

func (c *sequencedClient) Proxy(_ context.Context, _ router.Decision, prep providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	c.mu.Lock()
	i := len(c.bodies)
	c.bodies = append(c.bodies, append([]byte(nil), prep.Body...))
	c.mu.Unlock()
	if i < len(c.responses) {
		return c.responses[i](w)
	}
	return nil
}

func (c *sequencedClient) Passthrough(_ context.Context, _ providers.PreparedRequest, _ http.ResponseWriter, _ *http.Request) error {
	return nil
}

// TestProxyMessages_GeminiValidated400RetriesWithAuto reproduces Jerry's
// "Request contains an invalid argument" session: a tools-with-no-forced-choice
// Gemini 3.x turn goes out under functionCallingConfig.mode=VALIDATED, Gemini
// can't compile a tool schema into its decode grammar and 400s the whole
// request pre-commit, and the router rescues it by re-emitting the SAME tools
// under mode=AUTO. Asserts both attempts fire, the second carries AUTO, and the
// client sees a clean Anthropic stream rather than the upstream 400.
func TestProxyMessages_GeminiValidated400RetriesWithAuto(t *testing.T) {
	geminiSSE := `data: {"candidates":[{"content":{"parts":[{"text":"I am an AI assistant."}],"role":"model"},"index":0}]}` + "\n\n" +
		`data: {"candidates":[{"content":{"parts":[]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":4,"totalTokenCount":9}}` + "\n\n"

	client := &sequencedClient{
		responses: []func(w http.ResponseWriter) error{
			// Call 1: VALIDATED-mode INVALID_ARGUMENT, pre-commit (no write).
			func(http.ResponseWriter) error {
				return &providers.UpstreamStatusError{Status: http.StatusBadRequest}
			},
			// Call 2: AUTO mode compiles fine and streams a valid response.
			func(w http.ResponseWriter) error {
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, geminiSSE)
				return nil
			},
		},
	}

	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-3.1-pro-preview"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderGoogle: client}),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderGoogle: {}})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	body := []byte(`{"model":"gemini-3.1-pro-preview","stream":true,` +
		`"tools":[{"name":"Read","input_schema":{"type":"object","properties":{"file_path":{"type":"string"}},"required":["file_path"]}}],` +
		`"messages":[{"role":"user","content":"who are you"}]}`)

	err := svc.ProxyMessages(context.Background(), body, rec, req)
	require.NoError(t, err, "the AUTO-mode retry must rescue a VALIDATED-mode 400")

	require.Len(t, client.bodies, 2, "first VALIDATED attempt 400s, second AUTO attempt runs")
	assert.Contains(t, string(client.bodies[0]), `"mode":"VALIDATED"`, "first attempt requested VALIDATED decoding")
	assert.Contains(t, string(client.bodies[1]), `"mode":"AUTO"`, "the retry downgraded the tool mode to AUTO")
	assert.NotContains(t, string(client.bodies[1]), `"mode":"VALIDATED"`)

	respBody := rec.Body.String()
	assert.Contains(t, respBody, "event: message_start", "client sees the rescued Anthropic stream")
	assert.Contains(t, respBody, "event: message_stop")
}

// TestProxyMessages_GeminiNon400NotRetried guards the gate: a non-400 Gemini
// error (e.g. 503) must NOT trigger the AUTO downgrade — that path is reserved
// for VALIDATED-mode schema-grammar rejections, and re-emitting would waste an
// upstream call.
func TestProxyMessages_GeminiNon400NotRetried(t *testing.T) {
	client := &sequencedClient{
		responses: []func(w http.ResponseWriter) error{
			func(http.ResponseWriter) error {
				return &providers.UpstreamStatusError{Status: http.StatusServiceUnavailable}
			},
		},
	}

	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-3.1-pro-preview"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderGoogle: client}),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderGoogle: {}})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	body := []byte(`{"model":"gemini-3.1-pro-preview","stream":true,` +
		`"tools":[{"name":"Read","input_schema":{"type":"object","properties":{"file_path":{"type":"string"}},"required":["file_path"]}}],` +
		`"messages":[{"role":"user","content":"who are you"}]}`)

	_ = svc.ProxyMessages(context.Background(), body, rec, req)

	assert.Len(t, client.bodies, 1, "a 503 is not a VALIDATED-schema 400 — no AUTO retry")
}

// TestProxyMessages_OutputConfigFormat400RetriesWithoutIt reproduces a gateway
// 400 on output_config.format (Cortex documents the knob, so it goes out as
// written; only a rejection licenses one re-emit without it).
func TestProxyMessages_OutputConfigFormat400RetriesWithoutIt(t *testing.T) {
	anthropicSSE := "event: message_start\n" +
		`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-5","content":[],"stop_reason":null,"usage":{"input_tokens":5,"output_tokens":0}}}` + "\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

	client := &sequencedClient{
		responses: []func(w http.ResponseWriter) error{
			func(http.ResponseWriter) error {
				return &providers.UpstreamErrorResponse{
					Status: http.StatusBadRequest,
					Body:   []byte(`{"message":"output_config.format: Extra inputs are not permitted"}`),
				}
			},
			func(w http.ResponseWriter) error {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, anthropicSSE)
				return nil
			},
		},
	}

	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropicGateway, Model: "claude-sonnet-5"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropicGateway: client}),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropicGateway: {}})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	body := []byte(`{"model":"claude-sonnet-5","stream":true,"max_tokens":1024,` +
		`"output_config":{"format":{"type":"json_schema","schema":{"type":"object","properties":{"title":{"type":"string"}}}}},` +
		`"tools":[{"name":"Read","input_schema":{"type":"object","properties":{"file_path":{"type":"string"}},"required":["file_path"]}}],` +
		`"messages":[{"role":"user","content":"who are you"}]}`)

	require.NoError(t, svc.ProxyMessages(context.Background(), body, rec, req))

	require.Len(t, client.bodies, 2, "the rejected attempt is re-emitted once without the knob")
	assert.Contains(t, string(client.bodies[0]), `"output_config"`, "the knob goes out as the client wrote it")
	assert.NotContains(t, string(client.bodies[1]), "output_config", "the retry drops it, pruning the emptied container")
	assert.Contains(t, rec.Body.String(), "event: message_stop", "client sees the rescued stream, not the 400")
}

// A 400 that doesn't name the structured-output knob must not burn a second
// upstream call — an identical re-emit would just 400 again.
func TestProxyMessages_UnrelatedAnthropic400NotRetried(t *testing.T) {
	client := &sequencedClient{
		responses: []func(w http.ResponseWriter) error{
			func(http.ResponseWriter) error {
				return &providers.UpstreamErrorResponse{
					Status: http.StatusBadRequest,
					Body:   []byte(`{"message":"messages: at least one message is required"}`),
				}
			},
		},
	}

	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropicGateway, Model: "claude-sonnet-5"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropicGateway: client}),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropicGateway: {}})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	body := []byte(`{"model":"claude-sonnet-5","stream":true,"max_tokens":1024,` +
		`"output_config":{"format":{"type":"json_schema"}},"messages":[{"role":"user","content":"hi"}]}`)

	_ = svc.ProxyMessages(context.Background(), body, rec, req)

	assert.Len(t, client.bodies, 1, "only a knob rejection licenses the unstructured retry")
}
