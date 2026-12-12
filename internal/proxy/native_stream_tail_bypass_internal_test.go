package proxy

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/translate"
)

type failFinalDelimiterWriter struct {
	*httptest.ResponseRecorder
	err error
}

func (w *failFinalDelimiterWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "message_stop") {
		return 0, w.err
	}
	return w.ResponseRecorder.Write(p)
}

func TestBypassFinalizesNativeStreamTail(t *testing.T) {
	const tail = "event: message_stop\ndata: {\"type\":\"message_stop\"}"
	const start = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":7}}}\n\n"
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "delivered", true: "final write fails"}[fail], func(t *testing.T) {
			upstream := &fundingStreamProvider{bypassFakeProvider{respBody: start + tail}}
			svc := newBypassService(upstream)
			sink := newBypassCaptureTelemetry()
			svc.turnTelemetry.repo = sink
			keyUsage := &recordedKeyUsage{}
			svc.WithExternalKeyUsageRecorder(keyUsage)
			ctx := context.WithValue(t.Context(), requestcontext.InstallationIDContextKey{}, "11111111-1111-4111-8111-111111111111")
			ctx = context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{{ID: "synthetic-key", Provider: providers.ProviderAnthropic, Plaintext: []byte("synthetic")}})
			env, err := translate.ParseAnthropic([]byte(`{"model":"claude-sonnet-4-6","stream":true,"messages":[{"role":"user","content":"hello"}]}`))
			require.NoError(t, err)
			failure := errors.New("synthetic final write failure")
			rec := httptest.NewRecorder()
			var w http.ResponseWriter = rec
			if fail {
				w = &failFinalDelimiterWriter{ResponseRecorder: rec, err: failure}
			}
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", nil)
			err = svc.bypassToAnthropic(ctx, env, env.RoutingFeatures(), false, time.Now(), "synthetic", "synthetic", turntype.MainLoop, reasonUsageBypass, req, w)
			if fail {
				require.ErrorIs(t, err, failure)
			} else {
				require.NoError(t, err)
				assert.Contains(t, rec.Body.String(), tail+"\n\n")
			}
			assert.Equal(t, 1, upstream.dispatches)
			assert.Equal(t, []string{"synthetic-key"}, keyUsage.ids, "a completed upstream used the credential even if the client write failed")
			select {
			case <-sink.notify:
			case <-time.After(2 * time.Second):
				t.Fatal("bypass turn never persisted telemetry")
			}
			sink.mu.Lock()
			defer sink.mu.Unlock()
			require.Len(t, sink.rows, 1)
			assert.EqualValues(t, http.StatusOK, sink.rows[0].UpstreamStatusCode)
			assert.EqualValues(t, 7, sink.rows[0].InputTokens)
		})
	}
}
