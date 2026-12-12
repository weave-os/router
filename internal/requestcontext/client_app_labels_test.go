package requestcontext_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/requestcontext"
)

func TestCompletionLogClientApp(t *testing.T) {
	headers := http.Header{"X-App": {requestcontext.ClientAppDevinDesktop}}
	identity := requestcontext.ClientIdentityFromHeaders(headers)
	assert.Equal(t, requestcontext.ClientAppDevinDesktop, identity.ClientApp)
	assert.Equal(t, requestcontext.ClientAppDevinDesktop, requestcontext.CompletionLogClientApp(identity))

	evalHeaders := http.Header{"X-App": {requestcontext.EvalClientAppPrefix + requestcontext.ClientAppDevinDesktop}}
	assert.Equal(t, "eval", requestcontext.CompletionLogClientApp(requestcontext.ClientIdentityFromHeaders(evalHeaders)))

	assert.Equal(t, "other", requestcontext.CompletionLogClientApp(requestcontext.ClientIdentity{ClientApp: "custom-app"}))
	assert.Empty(t, requestcontext.CompletionLogClientApp(requestcontext.ClientIdentity{}))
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
		requestcontext.ClientAppAntigravity,
		requestcontext.ClientAppFreeHand,
		requestcontext.ClientAppDevinDesktop,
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
