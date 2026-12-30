package ingress

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

type structuredDispatchFailure struct{}

func (structuredDispatchFailure) Error() string { return "dispatch failure" }
func (structuredDispatchFailure) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("status", 429), slog.Group("details", slog.String("authorization", "synthetic-private"), slog.Bool("retry", true)))
}

func TestDispatchLogRedaction(t *testing.T) {
	transport := &url.Error{Op: "Post", URL: "https://synthetic-private@example.invalid/v1?%6bey=synthetic-private&alt=sse", Err: errors.New("timeout")}
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"safe", fmt.Errorf("route alpha: %w", errors.New("provider unavailable (503)")), `"route alpha: provider unavailable (503)"`},
		{"joined", errors.Join(fmt.Errorf("retry: %w", transport), errors.New("denied Bearer synthetic-private")), `"retry: Post \"https://%5BREDACTED%5D@example.invalid/v1?%6bey=%5BREDACTED%5D&alt=sse\": timeout\ndenied Bearer [REDACTED]"`},
		{"structured", structuredDispatchFailure{}, `{"status":429,"details":{"authorization":"[REDACTED]","retry":true}}`},
		{"header", errors.New("HTTP 403: X-Api-Key: synthetic-private (rejected)"), `"HTTP 403: X-Api-Key: [REDACTED] (rejected)"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&out, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
				if a.Key == slog.TimeKey {
					return slog.Attr{}
				}
				return a
			}})).With("request_id", "req-1", "model", "alpha", "route_ms", 17)
			before := tc.err.Error()
			LogDispatchErrorClass(logger, DispatchErrorClass{LogLevel: "warn", LogMessage: "route failed"}, tc.err)
			require.Equal(t, before, tc.err.Error())
			require.JSONEq(t, `{"level":"WARN","msg":"route failed","request_id":"req-1","model":"alpha","route_ms":17,"err":`+tc.want+`}`, out.String())
		})
	}
}
