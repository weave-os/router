package proxy_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const streamCutTurnBody = `{"model":"claude-opus-4-8","stream":true,"messages":[{"role":"user","content":"hi"}]}`

func captureCompletionLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	// Prime observability's sync.Once before overriding slog.Default.
	observability.Get()
	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &logBuf
}

// An upstream that dies after committing output leaves the turn unretryable,
// so the completion line is the only place the cut can be described: how far
// in, which frame was last, and who owned the failure.
func TestProxyMessages_CommittedStreamCutLogsDiagnostics(t *testing.T) {
	logBuf := captureCompletionLog(t)

	provider := &fakeProvider{
		proxyErr: io.ErrUnexpectedEOF,
		proxyResponse: func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			for _, frame := range []string{
				"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"model\":\"claude-opus-4-8\",\"usage\":{\"input_tokens\":1,\"output_tokens\":0}}}\n\n",
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"a\"}}\n\n",
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"b\"}}\n\n",
			} {
				_, _ = io.WriteString(w, frame)
			}
		},
	}
	svc := makeProxyService(
		router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-4-8", Reason: "test"},
		map[string]providers.Client{providers.ProviderAnthropic: provider},
	)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(streamCutTurnBody))
	require.Error(t, svc.ProxyMessages(context.Background(), []byte(streamCutTurnBody), rec, req))

	logged := logBuf.String()
	assert.Contains(t, logged, "prelude_committed=true")
	assert.Contains(t, logged, "stream_upstream_frames=3")
	assert.Contains(t, logged, "stream_last_upstream_event=content_block_delta",
		"the router's own error frame must not become the last upstream event")
	assert.Contains(t, logged, "stream_failure_class=upstream_eof")
	assert.Contains(t, logged, "stream_cut_elapsed_ms=")
	assert.Contains(t, logged, "stream_ms_since_last_upstream_frame=")
	assert.Contains(t, logged, fmt.Sprintf("stream_cut_request_bytes=%d", len(streamCutTurnBody)))
	assert.Contains(t, logged, "stream_cut_thinking=false")
	assert.Contains(t, logged, "stream_cut_replay_retryable=true",
		"an upstream EOF is the upstream's failure; the same request replayed fresh is worth trying")
}

// An upstream that opens a thinking block, goes silent, and is cut by the
// byte-idle watchdog has made nothing final on the client side; the completion
// line must say so, since that is what separates a cut the client retries
// from one it abandons.
func TestProxyMessages_ThinkingOnlyIdleCutReportsNoFinalBlocks(t *testing.T) {
	logBuf := captureCompletionLog(t)

	provider := &fakeProvider{
		proxyErr: fmt.Errorf("%w: %w", providers.ErrUpstreamIdleTimeout, context.Canceled),
		proxyResponse: func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			for _, frame := range []string{
				"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"model\":\"claude-opus-4-8\",\"usage\":{\"input_tokens\":1,\"output_tokens\":0}}}\n\n",
				"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"thinking\",\"thinking\":\"\"}}\n\n",
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"hm\"}}\n\n",
			} {
				_, _ = io.WriteString(w, frame)
			}
		},
	}
	svc := makeProxyService(
		router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-4-8", Reason: "test"},
		map[string]providers.Client{providers.ProviderAnthropic: provider},
	)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(streamCutTurnBody))
	require.Error(t, svc.ProxyMessages(context.Background(), []byte(streamCutTurnBody), rec, req))

	assert.Equal(t, http.StatusOK, rec.Code, "the status went out with the first provider byte")
	assert.Contains(t, rec.Body.String(), "event: error\ndata: ")
	assert.NotContains(t, rec.Body.String(), "message_stop", "the router does not fabricate a clean end to a cut turn")
	assert.Len(t, provider.proxyBodies, 1, "a committed stream is never re-dispatched")

	logged := logBuf.String()
	assert.Contains(t, logged, "prelude_committed=true")
	assert.Contains(t, logged, "stream_failure_class=idle_watchdog")
	assert.Contains(t, logged, "stream_upstream_frames=3")
	assert.Contains(t, logged, "stream_last_upstream_event=content_block_delta")
	assert.Contains(t, logged, "stream_upstream_blocks_completed=0")
	assert.Contains(t, logged, "stream_upstream_output_block_started=false")
}

// A client that hangs up mid-stream looks identical on the wire to an upstream
// cut; the class is what tells the two apart.
func TestProxyMessages_ClientCancelClassifiedSeparately(t *testing.T) {
	logBuf := captureCompletionLog(t)

	provider := &fakeProvider{
		proxyErr: context.Canceled,
		proxyResponse: func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			for _, frame := range []string{
				"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"model\":\"claude-opus-4-8\",\"usage\":{\"input_tokens\":1,\"output_tokens\":0}}}\n\n",
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"a\"}}\n\n",
			} {
				_, _ = io.WriteString(w, frame)
			}
		},
	}
	svc := makeProxyService(
		router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-4-8", Reason: "test"},
		map[string]providers.Client{providers.ProviderAnthropic: provider},
	)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(streamCutTurnBody))
	require.Error(t, svc.ProxyMessages(context.Background(), []byte(streamCutTurnBody), rec, req))

	logged := logBuf.String()
	assert.Contains(t, logged, "stream_failure_class=client_canceled")
	assert.Contains(t, logged, "stream_cut_replay_retryable=false",
		"a caller that hung up is not a failure a replay could recover")
	assert.Contains(t, logged, "stream_upstream_frames=2")
}

// A turn that streams to completion must add no stream-cut fields at all.
func TestProxyMessages_CleanStreamLogsNoStreamCutFields(t *testing.T) {
	logBuf := captureCompletionLog(t)

	provider := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"model\":\"claude-opus-4-8\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n")
		_, _ = io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}}
	svc := makeProxyService(
		router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-4-8", Reason: "test"},
		map[string]providers.Client{providers.ProviderAnthropic: provider},
	)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(streamCutTurnBody))
	require.NoError(t, svc.ProxyMessages(context.Background(), []byte(streamCutTurnBody), rec, req))

	assert.NotContains(t, logBuf.String(), "stream_failure_class")
}

// The translated path shares the prelude/commit plumbing, so a cut there must
// be described too — and the client must still get its in-stream error frame.
func TestProxyMessages_TranslatedPathStreamCutLogsDiagnostics(t *testing.T) {
	logBuf := captureCompletionLog(t)

	provider := &fakeProvider{
		proxyErr: io.ErrUnexpectedEOF,
		proxyResponse: func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"committed\"}\n\n")
		},
	}
	svc := makeProxyService(
		router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-luna", Reason: "test"},
		map[string]providers.Client{providers.ProviderOpenAI: provider},
	)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(streamCutTurnBody))
	require.Error(t, svc.ProxyMessages(context.Background(), []byte(streamCutTurnBody), rec, req))

	assert.Contains(t, logBuf.String(), "stream_failure_class=upstream_eof")
	assert.Contains(t, rec.Body.String(), "event: error")
}

// A chat upstream that answers 200 and then reports its failure in-stream
// returns cleanly from the provider call, so only the translator can tell the
// turn failed. Before output that is an attempt the engine retries; after
// output it is a cut the client must see.
func TestProxyMessages_InStreamUpstreamErrorIsNotACompletedTurn(t *testing.T) {
	const (
		text  = "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial answer\"},\"finish_reason\":null}]}\n\n"
		fails = "data: {\"id\":\"c1\",\"error\":{\"code\":\"server_error\",\"message\":\"provider disconnected\"},\"choices\":[{\"index\":0,\"delta\":{\"content\":\"\"},\"finish_reason\":\"error\"}]}\n\ndata: [DONE]\n\n"
	)
	for _, tc := range []struct {
		name      string
		frames    string
		committed bool
	}{
		{name: "after output", frames: text + fails, committed: true},
		{name: "before output", frames: fails},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, tc.frames)
			}}
			svc := makeProxyService(
				router.Decision{Provider: providers.ProviderOpenRouter, Model: "qwen/qwen3-coder", Reason: "test"},
				map[string]providers.Client{providers.ProviderOpenRouter: provider},
			)
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(streamCutTurnBody))

			require.Error(t, svc.ProxyMessages(context.Background(), []byte(streamCutTurnBody), rec, req))

			assert.NotContains(t, rec.Body.String(), "message_stop", "the router does not fabricate a clean end to a failed turn")
			if tc.committed {
				assert.Len(t, provider.proxyBodies, 1, "a committed stream is never re-dispatched")
				assert.Contains(t, rec.Body.String(), "event: error\ndata: ")
				return
			}
			assert.Greater(t, len(provider.proxyBodies), 1, "a failure before any output is retried, not served as an empty turn")
		})
	}
}

// The proxy starts another attempt only while nothing but the prelude has
// reached the client, so the reset between attempts never runs over output
// items a Responses client already holds.
func TestProxyOpenAIResponses_FailureAfterAnOutputItemIsNotRedispatched(t *testing.T) {
	const (
		body = `{"model":"gpt-5.6-sol","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`
		text = "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial answer\"},\"finish_reason\":null}]}\n\n"
		call = "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_a\",\"type\":\"function\",\"function\":{\"name\":\"Read\",\"arguments\":\"{}\"}}]},\"finish_reason\":null}]}\n\n"
	)
	for name, frames := range map[string]string{"text": text, "tool call": call, "text, tool call, text": text + call + text} {
		t.Run(name, func(t *testing.T) {
			provider := &fakeProvider{proxyErr: io.ErrUnexpectedEOF, proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, frames)
			}}
			svc := makeProxyService(
				router.Decision{Provider: providers.ProviderOpenRouter, Model: "qwen/qwen3-coder", Reason: "test"},
				map[string]providers.Client{providers.ProviderOpenRouter: provider},
			)
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader(body))

			require.Error(t, svc.ProxyOpenAIResponses(context.Background(), []byte(body), rec, req))

			assert.Len(t, provider.proxyBodies, 1)
			assert.Contains(t, rec.Body.String(), "response.failed")
		})
	}
}
