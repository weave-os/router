package proxy_test

// Regression coverage for the downstream SSE keepalive on the OpenAI surfaces.
//
// A client times a stream out on received BYTES, not on semantic events (see
// the #1001 commit body). sse.KeepaliveWriter bounds that byte-idle gap on the
// Anthropic Messages surface; these tests pin the same protection on OpenAI
// Chat Completions and on both the translated and native-passthrough OpenAI
// Responses paths, and pin the kill switch and the retry/partial-frame
// invariants. They use a synthetic upstream and an idle-sensitive downstream
// writer, with no provider credentials or managed infrastructure.

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/sse"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

const (
	testKeepaliveInterval = 20 * time.Millisecond
	testDownstreamBudget  = 60 * time.Millisecond
	testUpstreamPause     = 250 * time.Millisecond
)

// idleSensitiveWriter models a downstream intermediary that abandons the stream
// when no bytes arrive for longer than budget. It never blocks the proxy; it
// records the largest gap between writes, so a test can assert the client-leg
// behaviour directly.
type idleSensitiveWriter struct {
	inner  http.ResponseWriter
	budget time.Duration

	mu         sync.Mutex
	last       time.Time
	maxGap     time.Duration
	keepalives int
	pings      int
	started    bool
}

func newIdleSensitiveWriter(inner http.ResponseWriter) *idleSensitiveWriter {
	return &idleSensitiveWriter{inner: inner, budget: testDownstreamBudget}
}

func (w *idleSensitiveWriter) Header() http.Header { return w.inner.Header() }
func (w *idleSensitiveWriter) WriteHeader(code int) {
	w.mu.Lock()
	if !w.started {
		w.started = true
		w.last = time.Now()
	}
	w.mu.Unlock()
	w.inner.WriteHeader(code)
}

func (w *idleSensitiveWriter) Write(p []byte) (int, error) {
	now := time.Now()
	w.mu.Lock()
	if w.started {
		if gap := now.Sub(w.last); gap > w.maxGap {
			w.maxGap = gap
		}
	} else {
		w.started = true
	}
	if isOpenAIKeepalive(p) {
		w.keepalives++
	}
	if bytes.Contains(p, []byte("event: ping")) {
		w.pings++
	}
	w.last = now
	w.mu.Unlock()
	return w.inner.Write(p)
}

func (w *idleSensitiveWriter) Flush() {
	if f, ok := w.inner.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *idleSensitiveWriter) tripped() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.started && w.maxGap > w.budget
}

func (w *idleSensitiveWriter) keepaliveCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.keepalives
}

func (w *idleSensitiveWriter) pingCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.pings
}

// isOpenAIKeepalive reports only the exact periodic comment frame. It ignores
// unrelated comments such as ": routing complete".
func isOpenAIKeepalive(p []byte) bool {
	return bytes.Contains(p, []byte(": keepalive\n\n"))
}

// pausingResponsesUpstream answers a healthy Responses stream that goes silent
// for pause between the first frame and the terminal frame.
func pausingResponsesUpstream(pause time.Duration) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flush(w)
		io := func(s string) { _, _ = w.Write([]byte(s)); flush(w) }
		io(`data: {"type":"response.created","response":{"id":"resp_1","status":"in_progress"},"sequence_number":0}` + "\n\n")
		time.Sleep(pause)
		io(`data: {"type":"response.output_text.delta","output_index":0,"delta":"answer","sequence_number":1}` + "\n\n")
		io(`data: {"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]}],"usage":{"input_tokens":5,"output_tokens":2}},"sequence_number":2}` + "\n\n")
	}
}

func pausingAnthropicUpstream(pause time.Duration) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flush(w)
		io := func(s string) { _, _ = w.Write([]byte(s)); flush(w) }
		io("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"model\":\"claude-opus-4-8\",\"usage\":{\"input_tokens\":5,\"output_tokens\":0}}}\n\n")
		io("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
		io("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"thinking\"}}\n\n")
		time.Sleep(pause)
		io("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"answer\"}}\n\n")
		io("event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
		io("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}
}

func flush(w http.ResponseWriter) {
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func keepaliveReproService(provider providers.Client, decision router.Decision, keepalive time.Duration) *proxy.Service {
	formats := responsesBroadFormats(true)
	formats.Keepalive = keepalive
	return proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: decision},
		dispatch.NewClients(map[string]providers.Client{decision.Provider: provider}),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithIngress(formats).
		WithDeploymentKeyedProviders(map[string]struct{}{decision.Provider: {}}).
		WithRetrySleep(noRetrySleep)
}

// TestCodexDownstreamKeepalive_GapBySurface pins that a healthy upstream silent
// for longer than the client budget does not leave any streamed surface
// byte-idle: Anthropic Messages, OpenAI Chat, and OpenAI Responses all bound
// the client-leg gap to the configured interval.
func TestCodexDownstreamKeepalive_GapBySurface(t *testing.T) {
	const (
		pause             = testUpstreamPause
		keepaliveInterval = testKeepaliveInterval
	)

	t.Run("anthropic_messages_keepalive_bounds_gap", func(t *testing.T) {
		provider := &fakeProvider{proxyResponse: pausingAnthropicUpstream(pause)}
		svc := keepaliveReproService(provider, router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-4-8", Reason: "test"}, keepaliveInterval)
		rec := httptest.NewRecorder()
		guard := newIdleSensitiveWriter(rec)
		body := []byte(`{"model":"claude-opus-4-8","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		require.NoError(t, svc.ProxyMessages(context.Background(), body, guard, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)))
		require.False(t, guard.tripped(), "Anthropic keepalive must bound the client-leg gap to <= budget")
		require.GreaterOrEqual(t, guard.pingCount(), 2, "Anthropic must emit periodic ping events during the pause")
	})

	t.Run("openai_chat_keepalive_bounds_gap", func(t *testing.T) {
		provider := &fakeProvider{proxyResponse: pausingResponsesUpstream(pause)}
		svc := keepaliveReproService(provider, router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-sol", Reason: "test"}, keepaliveInterval)
		guard := newIdleSensitiveWriter(httptest.NewRecorder())
		body := []byte(`{"model":"gpt-5.6-sol","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		require.NoError(t, svc.ProxyOpenAIChatCompletion(authedCtx(uuid.NewString()), body, guard, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)))
		require.False(t, guard.tripped(), "OpenAI Chat keepalive must bound the client-leg gap to <= budget")
		require.GreaterOrEqual(t, guard.keepaliveCount(), 2, "OpenAI Chat must emit periodic keepalives during the pause")
	})

	t.Run("openai_responses_keepalive_bounds_gap", func(t *testing.T) {
		provider := &fakeProvider{proxyResponse: pausingResponsesUpstream(pause)}
		svc := keepaliveReproService(provider, router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-sol", Reason: "test"}, keepaliveInterval)
		guard := newIdleSensitiveWriter(httptest.NewRecorder())
		body := []byte(`{"model":"gpt-5.6-sol","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
		require.NoError(t, svc.ProxyOpenAIResponses(authedCtx(uuid.NewString()), body, guard, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)))
		require.False(t, guard.tripped(), "OpenAI Responses keepalive must bound the client-leg gap to <= budget")
		require.GreaterOrEqual(t, guard.keepaliveCount(), 2, "OpenAI Responses must emit periodic keepalives during the pause")
	})
}

// TestCodexDownstreamKeepalive_FastStreamNeverTrips is the negative control: a
// stream that never pauses must not trip the idle guard on any surface.
func TestCodexDownstreamKeepalive_FastStreamNeverTrips(t *testing.T) {
	provider := &fakeProvider{proxyResponse: pausingResponsesUpstream(0)}
	svc := keepaliveReproService(provider, router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-sol", Reason: "test"}, testKeepaliveInterval)
	guard := newIdleSensitiveWriter(httptest.NewRecorder())
	body := []byte(`{"model":"gpt-5.6-sol","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
	require.NoError(t, svc.ProxyOpenAIResponses(authedCtx(uuid.NewString()), body, guard, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)))
	require.False(t, guard.tripped(), "a stream with no silence must not trip the idle guard")
}

// Closing the sink must stop the periodic goroutine synchronously. Once the
// entrypoint returns, no upstream completion write or keepalive tick may mutate
// the downstream recorder or outlive cancellation.
func TestCodexDownstreamKeepalive_NoWritesAfterTerminal(t *testing.T) {
	provider := &fakeProvider{proxyResponse: pausingResponsesUpstream(0)}
	svc := keepaliveReproService(provider, router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-sol", Reason: "test"}, testKeepaliveInterval)
	rec := httptest.NewRecorder()
	body := []byte(`{"model":"gpt-5.6-sol","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
	require.NoError(t, svc.ProxyOpenAIResponses(authedCtx(uuid.NewString()), body, rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)))
	baseline := rec.Body.Len()
	baselineKeepalives := countOpenAIKeepalives(rec.Body.Bytes())
	time.Sleep(4 * testKeepaliveInterval)
	require.Equal(t, baseline, rec.Body.Len(), "no bytes may be written after terminal completion")
	require.Equal(t, baselineKeepalives, countOpenAIKeepalives(rec.Body.Bytes()), "the keepalive goroutine must stop with terminal completion")
}

func TestCodexDownstreamKeepalive_CancellationStopsKeepalive(t *testing.T) {
	rec := httptest.NewRecorder()
	provider := &fakeProvider{proxyResponse: pausingResponsesUpstream(testUpstreamPause)}
	svc := keepaliveReproService(provider, router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-sol", Reason: "test"}, testKeepaliveInterval)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := svc.ProxyOpenAIResponses(ctx, []byte(`{"model":"gpt-5.6-sol","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`), rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil))
	require.Error(t, err)
	baseline := rec.Body.Len()
	time.Sleep(4 * testKeepaliveInterval)
	require.Equal(t, baseline, rec.Body.Len(), "cancelled request must not write keepalives")
}

// abortingIdleWriter models an intermediary that drops the connection the
// moment the client-leg goes idle past budget: the first write after such a gap
// fails and no later byte is forwarded. This is the "otherwise healthy upstream
// fails because of downstream inactivity" case.
type abortingIdleWriter struct {
	inner  http.ResponseWriter
	budget time.Duration

	mu      sync.Mutex
	last    time.Time
	started bool
	aborted bool
}

func newAbortingIdleWriter(inner http.ResponseWriter, budget time.Duration) *abortingIdleWriter {
	return &abortingIdleWriter{inner: inner, budget: budget}
}

func (w *abortingIdleWriter) Header() http.Header { return w.inner.Header() }
func (w *abortingIdleWriter) WriteHeader(code int) {
	w.mu.Lock()
	if !w.started {
		w.started = true
		w.last = time.Now()
	}
	w.mu.Unlock()
	w.inner.WriteHeader(code)
}

func (w *abortingIdleWriter) Write(p []byte) (int, error) {
	now := time.Now()
	w.mu.Lock()
	if w.aborted {
		w.mu.Unlock()
		return 0, errDownstreamIdleAbort
	}
	if w.started && now.Sub(w.last) > w.budget {
		w.aborted = true
		w.mu.Unlock()
		return 0, errDownstreamIdleAbort
	}
	w.started = true
	w.last = now
	w.mu.Unlock()
	return w.inner.Write(p)
}

func (w *abortingIdleWriter) Flush() {
	if f, ok := w.inner.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *abortingIdleWriter) didAbort() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.aborted
}

var errDownstreamIdleAbort = errDownstreamIdle("downstream idle: connection dropped")

type errDownstreamIdle string

func (e errDownstreamIdle) Error() string { return string(e) }

// TestCodexDownstreamKeepalive_HealthyUpstreamFailsOnDownstreamIdle is the core
// regression: the upstream completes cleanly, but an intermediary drops the
// connection after budget of client-leg silence. With keepalives on, no streamed
// surface idles long enough to be dropped and every terminal event is delivered.
func TestCodexDownstreamKeepalive_HealthyUpstreamFailsOnDownstreamIdle(t *testing.T) {
	const (
		pause  = 200 * time.Millisecond
		budget = 50 * time.Millisecond
		kipal  = 15 * time.Millisecond
	)

	t.Run("anthropic_messages_survives", func(t *testing.T) {
		provider := &fakeProvider{proxyResponse: pausingAnthropicUpstream(pause)}
		svc := keepaliveReproService(provider, router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-4-8", Reason: "test"}, kipal)
		rec := httptest.NewRecorder()
		guard := newAbortingIdleWriter(rec, budget)
		body := []byte(`{"model":"claude-opus-4-8","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		require.NoError(t, svc.ProxyMessages(context.Background(), body, guard, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)))
		require.False(t, guard.didAbort(), "keepalive must keep the Anthropic client-leg alive")
		require.Contains(t, rec.Body.String(), "message_stop")
	})

	t.Run("openai_chat_survives", func(t *testing.T) {
		provider := &fakeProvider{proxyResponse: pausingResponsesUpstream(pause)}
		svc := keepaliveReproService(provider, router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-sol", Reason: "test"}, kipal)
		rec := httptest.NewRecorder()
		guard := newAbortingIdleWriter(rec, budget)
		body := []byte(`{"model":"gpt-5.6-sol","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		require.NoError(t, svc.ProxyOpenAIChatCompletion(authedCtx(uuid.NewString()), body, guard, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)))
		require.False(t, guard.didAbort(), "keepalive must keep the Chat client-leg alive")
		require.Contains(t, rec.Body.String(), "[DONE]", "the terminal chunk must be delivered")
		require.Equal(t, []providers.Endpoint{providers.EndpointResponses}, provider.proxyEndpoints, "the Chat surface must dispatch through the upstream Responses endpoint")
	})

	t.Run("openai_responses_translated_survives", func(t *testing.T) {
		provider := &fakeProvider{proxyResponse: pausingResponsesUpstream(pause)}
		svc := keepaliveReproService(provider, router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-sol", Reason: "test"}, kipal)
		rec := httptest.NewRecorder()
		guard := newAbortingIdleWriter(rec, budget)
		body := []byte(`{"model":"gpt-5.6-sol","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
		require.NoError(t, svc.ProxyOpenAIResponses(authedCtx(uuid.NewString()), body, guard, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)))
		require.False(t, guard.didAbort(), "keepalive must keep the translated Responses client-leg alive")
		require.Contains(t, rec.Body.String(), "response.completed", "the terminal event must be delivered")
		require.Equal(t, []providers.Endpoint{providers.EndpointResponses}, provider.proxyEndpoints, "the translated Responses surface must dispatch through the upstream Responses endpoint")
	})

	t.Run("openai_responses_native_passthrough_survives", func(t *testing.T) {
		provider := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flush(w)
			_, _ = w.Write([]byte("event: response.created\ndata: {\"type\":\"response.created\",\"sequence_number\":0,\"response\":{\"id\":\"resp_1\",\"status\":\"in_progress\",\"model\":\"gpt-5.6-sol\"}}\n\n"))
			flush(w)
			time.Sleep(pause)
			_, _ = w.Write([]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"sequence_number\":1,\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"model\":\"gpt-5.6-sol\",\"output\":[{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"done\"}]}]}}\n\n"))
			flush(w)
		}}
		svc := keepaliveReproService(provider, router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-sol", Reason: "test"}, kipal)
		rec := httptest.NewRecorder()
		guard := newAbortingIdleWriter(rec, budget)
		body := []byte(`{"model":"gpt-5.6-sol","stream":true,"input":[{"type":"reasoning","id":"rs_0","encrypted_content":"opaque"},{"type":"message","role":"user","content":[{"type":"input_text","text":"continue"}]}]}`)
		require.NoError(t, svc.ProxyOpenAIResponses(codexNativeResponsesCtx(), body, guard, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)))
		require.False(t, guard.didAbort(), "keepalive must keep the native passthrough client-leg alive")
		require.Contains(t, rec.Body.String(), "response.completed", "the terminal event must be delivered")
		require.Equal(t, []providers.Endpoint{providers.EndpointResponses}, provider.proxyEndpoints, "native passthrough must dispatch through the upstream Responses endpoint")
	})
}

// TestCodexDownstreamKeepalive_DisabledLeavesStreamUnpadded pins the kill
// switch: with ROUTER_SSE_KEEPALIVE_INTERVAL_SECONDS=0 the OpenAI surfaces stay
// byte-for-byte what they were before, so an operator can turn the padding off.
func TestCodexDownstreamKeepalive_DisabledLeavesStreamUnpadded(t *testing.T) {
	const (
		pause  = 120 * time.Millisecond
		budget = 40 * time.Millisecond
	)

	t.Run("openai_chat_unpadded", func(t *testing.T) {
		provider := &fakeProvider{proxyResponse: pausingResponsesUpstream(pause)}
		svc := keepaliveReproService(provider, router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-sol", Reason: "test"}, 0)
		rec := httptest.NewRecorder()
		guard := newAbortingIdleWriter(rec, budget)
		body := []byte(`{"model":"gpt-5.6-sol","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		_ = svc.ProxyOpenAIChatCompletion(authedCtx(uuid.NewString()), body, guard, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil))
		require.True(t, guard.didAbort(), "with keepalives disabled the Chat client-leg must idle and drop")
		require.NotContains(t, rec.Body.String(), ": keepalive")
	})

	t.Run("openai_responses_unpadded", func(t *testing.T) {
		provider := &fakeProvider{proxyResponse: pausingResponsesUpstream(pause)}
		svc := keepaliveReproService(provider, router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-sol", Reason: "test"}, 0)
		rec := httptest.NewRecorder()
		guard := newAbortingIdleWriter(rec, budget)
		body := []byte(`{"model":"gpt-5.6-sol","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
		_ = svc.ProxyOpenAIResponses(authedCtx(uuid.NewString()), body, guard, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil))
		require.True(t, guard.didAbort(), "with keepalives disabled the Responses client-leg must idle and drop")
		require.NotContains(t, rec.Body.String(), ": keepalive")
	})
}

// TestCodexDownstreamKeepalive_NegativeControls pins the boundaries of the fix.
func TestCodexDownstreamKeepalive_NegativeControls(t *testing.T) {
	keepaliveInterval := testKeepaliveInterval

	t.Run("same_binding_retry_after_early_failure_is_not_padded", func(t *testing.T) {
		// The first attempt fails before any byte; the second completes. The
		// keepalive must not have committed the failed attempt.
		failFirst := &statusThenOKProvider{}
		svc := keepaliveReproService(failFirst, router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-sol", Reason: "test"}, keepaliveInterval)
		rec := httptest.NewRecorder()
		guard := newAbortingIdleWriter(rec, 50*time.Millisecond)
		body := []byte(`{"model":"gpt-5.6-sol","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
		err := svc.ProxyOpenAIResponses(authedCtx(uuid.NewString()), body, guard, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil))
		require.NoError(t, err, "same-binding retry must deliver the successful stream")
		require.GreaterOrEqual(t, failFirst.calls, 2, "an early failure must be retried, not frozen by a keepalive")
		require.Contains(t, rec.Body.String(), "response.completed", "the terminal response must be delivered")
		require.Equal(t, 0, countOpenAIKeepalives(rec.Body.Bytes()), "the failed first attempt must remain uncommitted")
	})

	// Cross-provider fallback is a distinct seam from same-binding retry: the
	// primary provider is abandoned entirely and a sibling provider serves. The
	// fallback fixture must answer in the wire format dispatch actually prepared
	// for it (Chat Completions or Responses), so it models a real upstream rather
	// than a mistyped one. A failed primary must not pre-commit a keepalive.
	t.Run("cross_provider_fallback_serves_in_prepared_protocol", func(t *testing.T) {
		primary := &alwaysUnavailableProvider{}
		fallback := &protocolAwareProvider{}
		route := withCandidates(router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-4-7", Reason: "test"},
			map[string]string{"gpt-5.6-sol": providers.ProviderOpenAI}, "gpt-5.6-sol")
		formats := responsesBroadFormats(true)
		formats.Keepalive = keepaliveInterval
		svc := proxy.WithStrategyPorts(proxy.NewService(
			&fakeRouter{decision: route},
			dispatch.NewClients(map[string]providers.Client{
				providers.ProviderAnthropic: primary,
				providers.ProviderOpenAI:    fallback,
			}), nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
			WithIngress(formats).
			WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenAI: {}}).
			WithRetrySleep(noRetrySleep)
		rec := httptest.NewRecorder()
		guard := newAbortingIdleWriter(rec, testDownstreamBudget)
		body := []byte(`{"model":"claude-opus-4-7","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
		require.NoError(t, svc.ProxyOpenAIResponses(authedCtx(uuid.NewString()), body, guard, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)))
		require.NotEmpty(t, fallback.endpoints, "the sibling provider must receive the fallback dispatch")
		require.False(t, guard.didAbort(), "fallback keepalive must keep the client-leg alive")
		require.Contains(t, rec.Body.String(), "response.completed", "the fallback must deliver a terminal event to the caller")
		require.Equal(t, 0, countOpenAIKeepalives(rec.Body.Bytes()), "the failed primary must not pre-commit before cross-provider fallback")
	})

	t.Run("partial_frame_is_not_split", func(t *testing.T) {
		rec := httptest.NewRecorder()
		kw := sse.NewKeepaliveWriter(rec, []byte(": keepalive\n\n"), 10*time.Millisecond)
		_, _ = kw.Write([]byte("data: {\"type\":\"response.output_text.delta\""))
		time.Sleep(40 * time.Millisecond)
		preBoundary := rec.Body.String()
		require.NotContains(t, preBoundary, ": keepalive", "no comment may appear mid-record")
		_, _ = kw.Write([]byte(",\"delta\":\"x\"}\n\n"))
		time.Sleep(40 * time.Millisecond)
		kw.Close()
		after := rec.Body.String()[len(preBoundary):]
		require.Contains(t, after, ": keepalive", "comment fires after the record boundary")
	})

	t.Run("clean_stream_has_no_keepalive_body", func(t *testing.T) {
		// A keepalive comment is an SSE comment, which a Responses client ignores;
		// a healthy no-pause stream must still parse to the same terminal event.
		provider := &fakeProvider{proxyResponse: pausingResponsesUpstream(0)}
		svc := keepaliveReproService(provider, router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-sol", Reason: "test"}, keepaliveInterval)
		rec := httptest.NewRecorder()
		body := []byte(`{"model":"gpt-5.6-sol","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
		require.NoError(t, svc.ProxyOpenAIResponses(authedCtx(uuid.NewString()), body, rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)))
		for _, line := range strings.Split(rec.Body.String(), "\n") {
			if strings.HasPrefix(line, ": keepalive") {
				continue
			}
			require.False(t, strings.HasPrefix(line, ":"), "only our keepalive comment may appear")
		}
		require.Contains(t, rec.Body.String(), "response.completed")
	})
}

func countOpenAIKeepalives(data []byte) int {
	return bytes.Count(data, []byte(": keepalive\n\n"))
}

// alwaysUnavailableProvider fails every dispatch before writing a byte, so the
// proxy must abandon the primary and fall back to a sibling provider.
type alwaysUnavailableProvider struct{}

func (alwaysUnavailableProvider) SupportsSubscriptions() bool { return true }
func (alwaysUnavailableProvider) Proxy(context.Context, router.Decision, providers.PreparedRequest, http.ResponseWriter, *http.Request) error {
	return &providers.UpstreamErrorResponse{Status: http.StatusServiceUnavailable, Body: []byte(`{"error":{"message":"unavailable"}}`)}
}
func (alwaysUnavailableProvider) Passthrough(context.Context, providers.PreparedRequest, http.ResponseWriter, *http.Request) error {
	return nil
}

// protocolAwareProvider answers in the wire format matching the endpoint the
// proxy actually prepared for it. A Chat Completions dispatch receives Chat
// Completions frames (with the [DONE] terminal); a Responses dispatch receives
// Responses frames (with the response.completed terminal). This keeps the
// synthetic upstream faithful to the real prepared request instead of assuming
// an endpoint the router may not have selected.
type protocolAwareProvider struct {
	endpoints []providers.Endpoint
}

func (*protocolAwareProvider) SupportsSubscriptions() bool { return true }

func (p *protocolAwareProvider) Proxy(_ context.Context, _ router.Decision, prep providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	p.endpoints = append(p.endpoints, prep.Endpoint)
	if prep.Endpoint == providers.EndpointResponses {
		writeResponsesTerminalStream(w)
		return nil
	}
	writeChatCompletionsTerminalStream(w)
	return nil
}

func (*protocolAwareProvider) Passthrough(context.Context, providers.PreparedRequest, http.ResponseWriter, *http.Request) error {
	return nil
}

func writeResponsesTerminalStream(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	flush(w)
	_, _ = w.Write([]byte("event: response.created\ndata: {\"type\":\"response.created\",\"sequence_number\":0,\"response\":{\"id\":\"resp_1\",\"status\":\"in_progress\",\"model\":\"gpt-5.6-sol\"}}\n\n"))
	flush(w)
	_, _ = w.Write([]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"sequence_number\":1,\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"model\":\"gpt-5.6-sol\",\"output\":[{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"done\"}]}]}}\n\n"))
	flush(w)
}

func writeChatCompletionsTerminalStream(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	flush(w)
	_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-x\",\"object\":\"chat.completion.chunk\",\"model\":\"gpt-5.6-sol\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"done\"},\"finish_reason\":null}]}\n\n"))
	flush(w)
	_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-x\",\"object\":\"chat.completion.chunk\",\"model\":\"gpt-5.6-sol\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"))
	flush(w)
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
	flush(w)
}

// statusThenOKProvider fails the first dispatch with a 503 before any byte and
// serves the second, so the prelude must remain uncommitted across the retry.
type statusThenOKProvider struct {
	calls int
}

func (p *statusThenOKProvider) SupportsSubscriptions() bool { return true }
func (p *statusThenOKProvider) Proxy(ctx context.Context, _ router.Decision, _ providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	p.calls++
	if p.calls == 1 {
		return &providers.UpstreamErrorResponse{Status: http.StatusServiceUnavailable, Body: []byte(`{"error":{"message":"unavailable"}}`)}
	}
	pausingResponsesUpstream(0)(w)
	return nil
}

func (p *statusThenOKProvider) Passthrough(context.Context, providers.PreparedRequest, http.ResponseWriter, *http.Request) error {
	return nil
}
