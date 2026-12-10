package requestcontext_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/requestcontext"
)

func TestSupportsRoutingMarker(t *testing.T) {
	supported := []string{
		requestcontext.ClientAppClaudeCode,
		requestcontext.ClientAppCodex,
		requestcontext.ClientAppCopilot,
		requestcontext.ClientAppCursor,
		requestcontext.ClientAppGeminiCLI,
		requestcontext.ClientAppOpencode,
		requestcontext.ClientAppPi,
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
