package proxy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/telemetry/capture"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProxyGeminiGenerateContent_RecordsSpiralSignalsInTelemetry(t *testing.T) {
	telemetryRepo := &auxTelemetryRepo{}
	upstream := &bypassFakeProvider{
		respBody: `{"candidates":[{"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":120,"candidatesTokenCount":20}}`,
	}
	svc := withHMMPorts(NewService(
		staticRouter{decision: router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-2.5-pro", Reason: "cluster"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderGoogle: upstream}),
		nil, nil, false, providers.ProviderGoogle, "gemini-2.5-flash",
		newBypassCaptureTelemetry(),
	))
	svc.turnTelemetry.repo = telemetryRepo
	svc.turnTelemetry.flags = TelemetryFlags{TurnSignalCapture: true}
	svc.captureMode = capture.Full

	contents := []any{
		map[string]any{"role": "user", "parts": []any{map[string]any{"text": "fix tests"}}},
	}
	for i := range 20 {
		resp := map[string]any{"output": "ok"}
		if i >= 17 {
			resp = map[string]any{"error": "FAILED: test_a"}
		}
		contents = append(contents,
			map[string]any{"role": "model", "parts": []any{
				map[string]any{"functionCall": map[string]any{"name": "bash", "args": map[string]any{"command": "go test ./..."}}},
			}},
			map[string]any{"role": "user", "parts": []any{
				map[string]any{"functionResponse": map[string]any{"name": "bash", "response": resp}},
			}},
		)
	}
	body, err := json.Marshal(map[string]any{
		"model":    "gemini-2.5-pro",
		"stream":   false,
		"contents": contents,
	})
	require.NoError(t, err)

	ctx := auxTestContext(uuid.New())
	ctx = context.WithValue(ctx, requestcontext.PolicyTrainingAllowedContextKey{}, true)
	ctx = context.WithValue(ctx, credentials.ManagedSubscriptionEnrollmentUnavailableContextKey{}, true)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", strings.NewReader(""))
	require.NoError(t, svc.ProxyGeminiGenerateContent(ctx, body, rec, req))

	rows := telemetryRepo.waitForRows(1)
	require.Len(t, rows, 1)
	row := rows[0]
	require.NotNil(t, row.SpiralToolCallCount)
	assert.Equal(t, int32(20), *row.SpiralToolCallCount)
	require.NotNil(t, row.SpiralErrStreak)
	assert.Equal(t, int32(3), *row.SpiralErrStreak)
	require.NotNil(t, row.SpiralRepeatFrac)
	assert.InDelta(t, 1.0, *row.SpiralRepeatFrac, 1e-9)
	assert.Contains(t, row.SpiralReasons, "err_streak")
	assert.Contains(t, row.SpiralReasons, "repetition")
}
