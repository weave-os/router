package proxy_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

func TestBYOKRateLimitGolden(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(streamName(stream), func(t *testing.T) {
			const backupSecret = "synthetic-backup-bearer"
			key := byokKey(providers.ProviderAnthropic, goldenBYOKAnthropic+"\n"+backupSecret, auth.FundingPriorityKeyFirst)
			key.AuthType = auth.AuthTypeBearer
			key.BaseURL = "https://gateway.example.test"
			scenario := credentialCase{
				name: "gateway_key_rotation", stream: stream,
				decisions: []router.Decision{goldenAnthropicDecision},
				upstreams: anthropicUp(goldenUpstreamError(http.StatusTooManyRequests, `{"error":{"type":"rate_limit_error"}}`), anthropicOK(stream, "ok")),
				ctx:       withBYOK(key),
				supplies:  []string{goldenBYOKAnthropic, backupSecret},
			}.scenario()
			scenario.credentials[backupSecret] = "backup"
			h := newGoldenHarness(t, scenario)
			trace := h.serve(t, scenario.ingress, scenario.requests[0])
			require.Nil(t, trace.DispatchError)
			require.Len(t, trace.Attempts, 2)
			for i, label := range []string{"byok_anthropic", "backup"} {
				attempt := trace.Attempts[i]
				require.Equal(t, providers.ProviderAnthropic, attempt.Provider)
				require.Equal(t, label, attempt.Resolved.Label)
				require.Equal(t, key.BaseURL, attempt.Resolved.BaseURL)
			}
			require.Len(t, trace.Billing, 1)
		})
	}
}
