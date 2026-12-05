package proxy_test

// Regression coverage for where the downstream SSE keepalive sits relative to
// the content-capture writer on the OpenAI Responses surface.
//
// A keepalive comment is transport padding for the client leg. It is not
// response content, so it must reach the client without ever entering the
// captured response body that is persisted as telemetry (io.response_body), and
// without spending capture-size budget that would truncate the capture. These
// tests drive the full ProxyOpenAIResponses path with a synthetic upstream that
// goes silent mid-stream, so the keepalive fires, then compare the client bytes
// with the captured bytes.
//
// Time is virtual: every request runs in a testing/synctest bubble, so the
// upstream pause and the keepalive ticker advance on the bubble clock and the
// number of keepalives is deterministic. Services are built outside the bubble
// because their background cache janitors are long-lived; only the request path
// and its timers run inside it.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/telemetry/capture"
)

const (
	captureKeepaliveInterval = 20 * time.Millisecond
	captureUpstreamPause     = 250 * time.Millisecond
	captureKeepaliveComment  = ": keepalive"
)

// callLogRecorder collects the router.call log records a turn emits.
type callLogRecorder struct {
	mu   sync.Mutex
	logs []telemetry.LogRecord
}

func (r *callLogRecorder) Record(telemetry.Span) {}
func (r *callLogRecorder) Flush()                {}
func (r *callLogRecorder) RecordLog(record telemetry.LogRecord) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.logs = append(r.logs, record)
}

// callLog returns the single router.call record's attributes.
func (r *callLogRecorder) callLog(t *testing.T) map[string]telemetry.AttrValue {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	var out map[string]telemetry.AttrValue
	for _, record := range r.logs {
		if record.Name != "router.call" {
			continue
		}
		require.Nil(t, out, "exactly one router.call record is expected")
		out = make(map[string]telemetry.AttrValue, len(record.Attrs))
		for _, attr := range record.Attrs {
			out[attr.Key] = attr.Value
		}
	}
	require.NotNil(t, out, "the turn must emit a router.call record")
	return out
}

// captureUpstream answers a healthy Responses stream that is silent for pause
// between the first frame and the terminal frame.
func captureUpstream(pause time.Duration) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		send := func(frame string) {
			_, _ = w.Write([]byte(frame))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		send("event: response.created\ndata: {\"type\":\"response.created\",\"sequence_number\":0,\"response\":{\"id\":\"resp_1\",\"status\":\"in_progress\",\"model\":\"gpt-5.6-sol\"}}\n\n")
		time.Sleep(pause)
		send("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"sequence_number\":1,\"output_index\":0,\"item_id\":\"msg_1\",\"content_index\":0,\"delta\":\"answer\"}\n\n")
		send("event: response.completed\ndata: {\"type\":\"response.completed\",\"sequence_number\":2,\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"model\":\"gpt-5.6-sol\",\"output\":[{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"answer\"}]}],\"usage\":{\"input_tokens\":5,\"output_tokens\":2}}}\n\n")
	}
}

type captureKeepaliveSurface struct {
	name string
	ctx  func() context.Context
	body string
}

// captureKeepaliveSurfaces covers both Responses protocol paths: the translated
// path, where the router re-emits Responses frames from a chat dispatch, and the
// native passthrough path, where upstream Responses bytes are forwarded as is.
func captureKeepaliveSurfaces() []captureKeepaliveSurface {
	return []captureKeepaliveSurface{
		{
			name: "translated",
			ctx:  func() context.Context { return authedCtx(uuid.NewString()) },
			body: `{"model":"gpt-5.6-sol","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`,
		},
		{
			name: "native_passthrough",
			ctx:  codexNativeResponsesCtx,
			body: `{"model":"gpt-5.6-sol","stream":true,"input":[{"type":"reasoning","id":"rs_0","encrypted_content":"opaque"},{"type":"message","role":"user","content":[{"type":"input_text","text":"continue"}]}]}`,
		},
	}
}

type capturedTurn struct {
	downstream string
	callLog    map[string]telemetry.AttrValue
}

// newCapturedResponsesService builds the service outside any synctest bubble.
func newCapturedResponsesService(keepalive time.Duration, captureMaxBytes int, pause time.Duration) *proxy.Service {
	provider := &fakeProvider{proxyResponse: captureUpstream(pause)}
	svc := keepaliveReproService(provider, router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-sol", Reason: "test"}, keepalive)
	return proxy.WithDeps(svc, proxy.Deps{Telemetry: proxy.TelemetryDeps{
		Clock:                  time.Now,
		ContentCapture:         capture.Full,
		ContentCaptureMaxBytes: captureMaxBytes,
	}})
}

// serveCapturedResponsesTurn runs one turn on the bubble clock.
func serveCapturedResponsesTurn(t *testing.T, svc *proxy.Service, surface captureKeepaliveSurface) capturedTurn {
	t.Helper()
	var turn capturedTurn
	synctest.Test(t, func(t *testing.T) {
		recorder := &callLogRecorder{}
		ctx := telemetry.WithRecorder(surface.ctx(), recorder)
		rec := httptest.NewRecorder()
		require.NoError(t, svc.ProxyOpenAIResponses(ctx, []byte(surface.body), rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)))
		turn = capturedTurn{downstream: rec.Body.String(), callLog: recorder.callLog(t)}
	})
	return turn
}

// TestResponsesKeepalive_ContentCaptureExcludesKeepalives pins that the client
// receives keepalive comments while the captured response body does not.
func TestResponsesKeepalive_ContentCaptureExcludesKeepalives(t *testing.T) {
	for _, surface := range captureKeepaliveSurfaces() {
		t.Run(surface.name, func(t *testing.T) {
			svc := newCapturedResponsesService(captureKeepaliveInterval, 1<<20, captureUpstreamPause)
			turn := serveCapturedResponsesTurn(t, svc, surface)

			require.GreaterOrEqual(t, strings.Count(turn.downstream, captureKeepaliveComment), 2,
				"the client must receive keepalive comments while the upstream is silent")
			require.Contains(t, turn.downstream, "response.completed", "the terminal event must still reach the client")

			captured := turn.callLog["io.response_body"].GetStringValue()
			require.NotEmpty(t, captured, "full capture must record the response body")
			require.NotContains(t, captured, captureKeepaliveComment, "transport keepalives are not response content")
			require.Contains(t, captured, "response.completed", "the captured body must still carry the terminal event")
			require.False(t, turn.callLog["io.truncated"].GetBoolValue())
		})
	}
}

// TestResponsesKeepalive_DoesNotSpendCaptureBudget pins that keepalive bytes
// cannot push a capture past its size cap. The cap is the size of the same turn
// captured with keepalives disabled plus a small slack: the router mints
// variable-length response and item IDs, so two runs of one turn differ by a few
// bytes. The slack stays well below the total keepalive padding of a long
// pause, so any keepalive byte that counted toward the cap would overflow it
// and drop the capture.
func TestResponsesKeepalive_DoesNotSpendCaptureBudget(t *testing.T) {
	const (
		idJitterSlack  = 48
		budgetInterval = 10 * time.Millisecond
		budgetPause    = 300 * time.Millisecond
		minKeepalives  = 10
	)
	for _, surface := range captureKeepaliveSurfaces() {
		t.Run(surface.name, func(t *testing.T) {
			baseline := serveCapturedResponsesTurn(t, newCapturedResponsesService(0, 1<<20, budgetPause), surface)
			require.Zero(t, strings.Count(baseline.downstream, captureKeepaliveComment), "the disabled baseline must carry no keepalives")
			require.False(t, baseline.callLog["io.truncated"].GetBoolValue())
			baselineBytes := baseline.callLog["io.response_bytes"].GetIntValue()
			require.Positive(t, baselineBytes)

			padded := serveCapturedResponsesTurn(t, newCapturedResponsesService(budgetInterval, int(baselineBytes)+idJitterSlack, budgetPause), surface)

			keepalives := strings.Count(padded.downstream, captureKeepaliveComment)
			require.GreaterOrEqual(t, keepalives, minKeepalives, "the keepalive must have fired often enough to exceed the slack")
			require.Greater(t, keepalives*len(captureKeepaliveComment+"\n\n"), idJitterSlack, "the padding must outweigh the slack")
			require.False(t, padded.callLog["io.truncated"].GetBoolValue(), "keepalive bytes must not truncate the capture")
			capturedBody := padded.callLog["io.response_body"].GetStringValue()
			require.NotEmpty(t, capturedBody, "the capture must survive with a recorded response body")
			require.NotContains(t, capturedBody, captureKeepaliveComment, "transport keepalives are not response content")
			require.Contains(t, capturedBody, "response.completed", "the captured body must carry the terminal event")
			require.LessOrEqual(t, padded.callLog["io.response_bytes"].GetIntValue(), baselineBytes+idJitterSlack,
				"captured size must not grow with keepalive padding")
		})
	}
}

// TestResponsesKeepalive_DisabledCapturesIdentically is the negative control:
// with the keepalive disabled the capture is untouched by this seam.
func TestResponsesKeepalive_DisabledCapturesIdentically(t *testing.T) {
	for _, surface := range captureKeepaliveSurfaces() {
		t.Run(surface.name, func(t *testing.T) {
			svc := newCapturedResponsesService(0, 1<<20, 0)
			turn := serveCapturedResponsesTurn(t, svc, surface)
			require.NotContains(t, turn.downstream, captureKeepaliveComment)
			require.NotContains(t, turn.callLog["io.response_body"].GetStringValue(), captureKeepaliveComment)
			require.Contains(t, turn.callLog["io.response_body"].GetStringValue(), "response.completed")
		})
	}
}
