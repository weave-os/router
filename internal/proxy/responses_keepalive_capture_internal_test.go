package proxy

// Wiring regression for the Responses keepalive relative to the capture writers.
//
// The content capture and the escalation capture both record the bytes the
// Responses writer emits, and both are persisted. A downstream keepalive comment
// is client-leg padding and must never enter either. prepareSinks is where the
// writer chain is composed, so this drives it directly with the escalation
// capture enabled and inspects both capture writers, which the end-to-end tests
// cannot reach.
//
// Time is virtual. The service is built outside the synctest bubble because its
// background cache janitors are long-lived; prepareSinks, which arms the
// keepalive ticker, and everything after it run inside the bubble.

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/router"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/telemetry/capture"
	"weave-os/router/internal/translate"
)

func responsesSinkFixture(t *testing.T, keepalive time.Duration, stream bool) (*chatTurnDispatch, *httptest.ResponseRecorder, **capture.Writer) {
	t.Helper()
	formats := ingress.New(0)
	formats.Keepalive = keepalive
	svc := WithDeps(withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, nil, false, "", "", nil)).WithIngress(formats),
		Deps{Telemetry: TelemetryDeps{Clock: time.Now, ContentCapture: capture.Full, ContentCaptureMaxBytes: 1 << 20}})

	body := `{"model":"gpt-5.6-sol","messages":[{"role":"user","content":"hi"}]}`
	if stream {
		body = `{"model":"gpt-5.6-sol","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	}
	env, err := translate.ParseOpenAI([]byte(body))
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	var escalationCapture *capture.Writer
	turn := &chatTurnDispatch{
		s:                 svc,
		w:                 translate.NewResponsesWriter(rec, "gpt-5.6-sol"),
		r:                 httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil),
		env:               env,
		routeRes:          routingpolicy.TurnRoute{EscalationOrdinal: 1},
		decision:          router.Decision{Provider: "openai", Model: "gpt-5.6-sol"},
		log:               slog.New(slog.NewTextHandler(io.Discard, nil)),
		escalationCapture: &escalationCapture,
	}
	return turn, rec, &escalationCapture
}

// TestPrepareSinks_ResponsesKeepaliveIsBelowEveryCapture pins that, on the
// Responses surface, the client receives keepalives while neither the content
// capture nor the escalation capture ever sees one.
func TestPrepareSinks_ResponsesKeepaliveIsBelowEveryCapture(t *testing.T) {
	turn, rec, escalationCapture := responsesSinkFixture(t, 10*time.Millisecond, true)
	synctest.Test(t, func(t *testing.T) {
		_, err := turn.prepareSinks(t.Context(), t.Context())
		// prepareSinks owns the keepalive from its first statement, including on
		// error, so release it immediately and on every exit path.
		defer turn.closeKeepalive()
		require.NoError(t, err)
		require.NotNil(t, turn.contentCap, "full capture must be armed")
		require.NotNil(t, *escalationCapture, "the escalation capture must be armed")

		// The prelude commit above is the first client write, which arms the
		// keepalive. Stay silent long enough for several to fire, then finish the
		// turn the way dispatchChatTurn does: stop the keepalive before reading.
		time.Sleep(150 * time.Millisecond)
		turn.closeKeepalive()

		require.GreaterOrEqual(t, strings.Count(rec.Body.String(), ": keepalive"), 3, "the client must receive keepalives")
		for name, writer := range map[string]*capture.Writer{"content": turn.contentCap, "escalation": *escalationCapture} {
			captured, _, ok := writer.Captured()
			require.True(t, ok, "%s capture must not overflow", name)
			require.NotEmpty(t, captured, "%s capture must record the Responses prelude", name)
			require.NotContains(t, string(captured), ": keepalive", "%s capture must exclude transport keepalives", name)
		}
	})
}

// completedChatBody is a valid non-streaming Chat Completions body, which the
// ResponsesWriter translates into a Responses JSON object on Finalize.
const completedChatBody = `{"id":"chatcmpl-1","object":"chat.completion","model":"gpt-5.6-sol","choices":[{"index":0,"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`

// TestPrepareSinks_ResponsesKeepaliveDisabled is the negative control for a
// disabled keepalive: the stream is silent for a long time on the bubble clock
// yet carries only the prelude, and the captures stay armed and clean.
func TestPrepareSinks_ResponsesKeepaliveDisabled(t *testing.T) {
	turn, rec, escalationCapture := responsesSinkFixture(t, 0, true)
	synctest.Test(t, func(t *testing.T) {
		_, err := turn.prepareSinks(t.Context(), t.Context())
		defer turn.closeKeepalive()
		require.NoError(t, err)

		time.Sleep(150 * time.Millisecond)
		turn.closeKeepalive()

		require.Contains(t, rec.Body.String(), "response.created", "the prelude must still reach the client")
		require.NotContains(t, rec.Body.String(), ": keepalive")
		for name, writer := range map[string]*capture.Writer{"content": turn.contentCap, "escalation": *escalationCapture} {
			require.NotNil(t, writer, "%s capture must be armed", name)
			captured, _, ok := writer.Captured()
			require.True(t, ok)
			require.Contains(t, string(captured), "response.created", "%s capture must record the prelude", name)
			require.NotContains(t, string(captured), ": keepalive")
		}
	})
}

// TestPrepareSinks_ResponsesNonStreamingEmitsNoKeepalive is the negative
// control for a non-streaming turn: with an interval that would fire, a valid
// response body is written and finalized, and the client and both captures
// carry exactly that body with no keepalive comment.
func TestPrepareSinks_ResponsesNonStreamingEmitsNoKeepalive(t *testing.T) {
	turn, rec, escalationCapture := responsesSinkFixture(t, 10*time.Millisecond, false)
	synctest.Test(t, func(t *testing.T) {
		_, err := turn.prepareSinks(t.Context(), t.Context())
		defer turn.closeKeepalive()
		require.NoError(t, err)

		turn.w.WriteHeader(http.StatusOK)
		_, err = turn.w.Write([]byte(completedChatBody))
		require.NoError(t, err)
		time.Sleep(150 * time.Millisecond)
		// Dispatch seals the prelude buffer when the upstream attempt succeeds, so
		// the next write commits it; the Responses writer then translates and
		// emits the buffered body.
		turn.responsesPreludeBuf.Seal()
		require.NoError(t, turn.responsesWriter.Finalize())
		turn.closeKeepalive()

		require.True(t, json.Valid(rec.Body.Bytes()), "the client must receive a JSON response body, got %q", rec.Body.String())
		require.Contains(t, rec.Body.String(), `"object":"response"`)
		require.NotContains(t, rec.Body.String(), ": keepalive")
		for name, writer := range map[string]*capture.Writer{"content": turn.contentCap, "escalation": *escalationCapture} {
			require.NotNil(t, writer, "%s capture must be armed", name)
			captured, _, ok := writer.Captured()
			require.True(t, ok)
			require.JSONEq(t, rec.Body.String(), string(captured), "%s capture must equal the client body", name)
		}
	})
}
