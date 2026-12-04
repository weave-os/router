package proxy

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/telemetry/capture"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCapturePrivacy_HashedTurn(t *testing.T) {
	const (
		user     = "synthetic-user-capture-sentinel"
		system   = "synthetic-system-capture-sentinel"
		response = "synthetic-response-capture-sentinel"
	)
	for _, deployment := range []capture.Mode{capture.Hashed, capture.Full} {
		t.Run(deployment.String(), func(t *testing.T) {
			upstream := &bypassFakeProvider{respBody: `{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"` + response + `"}],"model":"claude-opus-5","stop_reason":"end_turn","usage":{"input_tokens":20,"output_tokens":10}}`}
			svc := newFastModeService(router.Decision{Provider: providers.ProviderAnthropic, Model: fastOpusModel}, upstream)
			collector := newLogCollector(t)
			_, em := newServiceWithEmitter(t, deployment, nil, collector.server.URL)
			svc.turnTelemetry.emitter = em
			svc.captureMode = deployment
			var output bytes.Buffer
			ctx := observability.WithLogger(t.Context(), slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug})))
			if deployment == capture.Full {
				ctx = context.WithValue(ctx, requestcontext.InstallationCaptureModeContextKey{}, capture.Hashed)
			}
			body := []byte(`{"model":"claude-opus-5","system":"` + system + `","messages":[{"role":"user","content":"` + user + `"}]}`)
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", nil)
			require.NoError(t, svc.ProxyMessages(ctx, body, rec, req))
			require.NoError(t, em.Shutdown(context.Background()))
			require.Equal(t, http.StatusOK, rec.Code)
			assert.Contains(t, rec.Body.String(), response)
			assert.Contains(t, output.String(), "ProxyMessages start")
			assert.Contains(t, output.String(), `"message_count":1`)
			assert.Contains(t, output.String(), "ProxyMessages complete")
			for _, marker := range []string{user, system, response} {
				assert.NotContains(t, output.String(), marker)
				for _, exported := range collector.bodies {
					assert.NotContains(t, string(exported), marker)
				}
			}
			require.Equal(t, 1, collector.count(t))
			attrs := collector.attrs(t)
			assert.Len(t, attrs["io.request_sha256"], 64)
			assert.Len(t, attrs["io.response_sha256"], 64)
			assert.NotContains(t, attrs, "io.request_body")
			assert.NotContains(t, attrs, "io.response_body")
		})
	}
}

func TestCapturePrivacy_FullTurnOptIns(t *testing.T) {
	const prompt = "synthetic-full-capture-sentinel"
	for _, tc := range []struct {
		name     string
		redactor capture.Redactor
		captured string
	}{
		{name: "raw", captured: prompt},
		{name: "redacted", captured: "[REDACTED]", redactor: func(content string, _ capture.ContentKind) string {
			return strings.ReplaceAll(content, prompt, "[REDACTED]")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := &bypassFakeProvider{respBody: `{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"` + prompt + `"}],"model":"claude-opus-5","stop_reason":"end_turn","usage":{"input_tokens":20,"output_tokens":10}}`}
			svc := newFastModeService(router.Decision{Provider: providers.ProviderAnthropic, Model: fastOpusModel}, upstream)
			collector := newLogCollector(t)
			_, em := newServiceWithEmitter(t, capture.Full, tc.redactor, collector.server.URL)
			svc.turnTelemetry.emitter = em
			WithDeps(svc, Deps{Telemetry: TelemetryDeps{ContentCapture: capture.Full, ContentCaptureMaxBytes: 1 << 20, Redactor: tc.redactor}})
			var output bytes.Buffer
			ctx := observability.WithLogger(t.Context(), slog.New(slog.NewJSONHandler(&output, nil)))
			body := []byte(`{"model":"claude-opus-5","system":"` + prompt + `","messages":[{"role":"user","content":"` + prompt + `"}]}`)
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", nil)
			require.NoError(t, svc.ProxyMessages(ctx, body, rec, req))
			require.NoError(t, em.Shutdown(context.Background()))
			assert.Contains(t, rec.Body.String(), prompt, "capture must not change the client response")
			require.Equal(t, 1, collector.count(t))
			attrs := collector.attrs(t)
			assert.Contains(t, attrs["io.request_body"], tc.captured)
			assert.Contains(t, attrs["io.response_body"], tc.captured)
			if tc.redactor == nil {
				assert.Contains(t, output.String(), prompt)
				return
			}
			assert.Contains(t, output.String(), "ProxyMessages start")
			assert.NotContains(t, output.String(), prompt)
			assert.NotContains(t, string(collector.bodies[0]), prompt)
		})
	}
}
