package logsafe_test

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"testing"

	"weave-os/router/internal/observability/logsafe"

	"github.com/stretchr/testify/assert"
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

	redirect := &url.Error{Op: "Post", URL: "/next?key=synthetic-private&alt=sse", Err: errors.New("upstream returned a redirect, which is not followed")}
	completion := []any{"proxy_err", fmt.Errorf("upstream call: %w", redirect), "proxy_ms", 17}
	require.JSONEq(t, `{"level":"INFO","msg":"complete","proxy_err":"upstream call: Post \"/next?key=%5BREDACTED%5D&alt=sse\": upstream returned a redirect, which is not followed","proxy_ms":17}`, render(logsafe.Fields(completion)))
	require.Equal(t, "/next?key=synthetic-private&alt=sse", redirect.URL)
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

func TestLogHeaderAndJSONRedaction(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"403 Authorization: Digest username=\"synthetic\", nonce=\"private\", response=\"opaque\"\r\nstatus: failed", "403 Authorization: [REDACTED]\r\nstatus: failed"},
		{"Cookie: sid=synthetic; second=private\nretry: 1", "Cookie: [REDACTED]\nretry: 1"},
		{"Set-Cookie: sid=synthetic; HttpOnly\r\nstatus: failed", "Set-Cookie: [REDACTED]\r\nstatus: failed"},
		{`response: {\"api_key\":\"synthetic private\",\"status\":403}`, `response: {\"api_key\":\"[REDACTED]\",\"status\":403}`},
		{`response: {\\\"api_key\\\":\\\"synthetic private\\\",\\\"status\\\":403}`, `response: {\\\"api_key\\\":\\\"[REDACTED]\\\",\\\"status\\\":403}`},
		{"Authorization: Token \"synthetic private\" (denied)", "Authorization: [REDACTED] (denied)"},
		{"Authorization: Custom 'synthetic-private' status=401", "Authorization: [REDACTED] status=401"},
		{"Authorization: Token synthetic:part@value!&more, retry=false", "Authorization: [REDACTED], retry=false"},
		{"Authorization: opaque api_key: synthetic", "Authorization: [REDACTED] api_key: [REDACTED]"},
		{"Authorization: ApiKey @synthetic", "Authorization: [REDACTED]"},
		{"Authorization: Token \"synthetic private\r\nstatus: 403", "Authorization: [REDACTED]\r\nstatus: 403"},
		{"Proxy-Authorization: ApiKey 'synthetic private\nretry: 1", "Proxy-Authorization: [REDACTED]\nretry: 1"},
		{"Authorization: Token \"synthetic private", "Authorization: [REDACTED]"},
		{"Authorization: \"synthetic private\nstatus: 403", "Authorization: [REDACTED]\nstatus: 403"},
		{"Authorization: Token synthetic (denied)", "Authorization: [REDACTED] (denied)"},
		{"Proxy-Authorization: Custom-v2 synthetic-private, status=401", "Proxy-Authorization: [REDACTED], status=401"},
		{"secret: temporary timeout", "secret: [REDACTED] timeout"},
		{"Authorization: Negotiate synthetic-private (denied)", "Authorization: [REDACTED] (denied)"},
		{"Proxy-Authorization: ApiKey synthetic-private", "Proxy-Authorization: [REDACTED]"},
	} {
		assert.Equal(t, tc.want, logsafe.String(tc.input))
	}
}
