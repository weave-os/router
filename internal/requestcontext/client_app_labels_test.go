package requestcontext_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/requestcontext"
)

func TestCompletionLogClientAppLabels(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   requestcontext.ClientIdentity
		want string
	}{
		{"empty", requestcontext.ClientIdentity{}, ""},
		{"omp keeps its own label", requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppOmp}, requestcontext.ClientAppOmp},
		{"opencode", requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppOpencode}, requestcontext.ClientAppOpencode},
		{"unknown caller value is bounded", requestcontext.ClientIdentity{ClientApp: "my-custom-harness"}, "other"},
		{"eval wins over omp", requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppOmp, Eval: true}, "eval"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, requestcontext.CompletionLogClientApp(tc.id))
		})
	}
}

func TestSupportsRoutingMarker(t *testing.T) {
	supported := []string{
		requestcontext.ClientAppClaudeCode,
		requestcontext.ClientAppCodex,
		requestcontext.ClientAppCopilot,
		requestcontext.ClientAppCursor,
		requestcontext.ClientAppGeminiCLI,
		requestcontext.ClientAppOpencode,
		requestcontext.ClientAppPi,
		requestcontext.ClientAppOmp,
		requestcontext.ClientAppAntigravity,
		requestcontext.ClientAppFreeHand,
	}
	for _, app := range supported {
		assert.True(t, requestcontext.SupportsRoutingMarker(app), "expected harness %q to support routing markers", app)
	}

	unsupported := []string{
		"",
		"other",
		"custom-voice-agent",
		"pi-subagent",
		"openai-js",
	}
	for _, app := range unsupported {
		assert.False(t, requestcontext.SupportsRoutingMarker(app), "expected client %q not to receive routing markers", app)
	}
}
