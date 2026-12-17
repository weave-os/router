package logsafe_test

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"weave-os/router/internal/observability/logsafe"

	"github.com/stretchr/testify/require"
)

func TestLogFieldsFidelity(t *testing.T) {
	render := func(fields []any) string {
		var out bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&out, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		}}))
		logger.Info("complete", fields...)
		return out.String()
	}
	safe := []any{
		"decision_model", "provider/model-1:fast", "credential_source", "byok",
		"request_id", "00000000-0000-4000-8000-000000000001", "subscription_tier", "basic plan",
		"proxy_ms", int64(17), "has_tools", false, "planner_pin_cache_warm", nil,
		"proxy_err", errors.New("upstream returned status 429 (buffered)"),
	}
	require.Equal(t, render(safe), render(logsafe.Fields(safe)))
	fields := []any{"proxy_err", errors.New("retry: Authorization: Bearer synthetic-private"), "model", "sk-synthetic-private", "route_ms", 7, "api_key", "synthetic-private"}
	before := render(fields)
	require.JSONEq(t, `{"level":"INFO","msg":"complete","proxy_err":"retry: Authorization: [REDACTED]","model":"[REDACTED]","route_ms":7,"api_key":"[REDACTED]"}`, render(logsafe.Fields(fields)))
	require.Equal(t, before, render(fields))
}

func TestLogStringRedactsCredentials(t *testing.T) {
	for _, value := range []string{
		"Basic c3ludGhldGljOnRlc3Q=",
		"api_key_hash=" + strings.Repeat("a", 64),
		"https://example.invalid/path?access_token=synthetic-private&alt=sse",
		"refresh_token='synthetic private'",
		"rs_synthetic-private.payload.signature",
	} {
		safe := logsafe.String(value)
		require.Contains(t, safe, "[REDACTED]")
		require.NotContains(t, safe, "synthetic")
		require.NotContains(t, safe, "c3ludGhldGlj")
		require.NotContains(t, safe, strings.Repeat("a", 64))
	}
}
