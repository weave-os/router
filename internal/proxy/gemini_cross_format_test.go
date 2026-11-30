package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

func TestGeminiAttemptTargetIgnoresClientAnthropicHeaders(t *testing.T) {
	env, err := translate.ParseGemini([]byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	require.NoError(t, err)
	headers := http.Header{}
	headers.Set("anthropic-beta", "context-1m-2025-08-07")
	headers.Set("anthropic-version", "2099-01-01")
	decision := router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6"}
	opts := translate.EmitOptions{TargetModel: decision.Model, TargetProvider: decision.Provider, Capabilities: router.Lookup(decision.Model)}

	target, err := geminiAttemptTargetFor(env, headers, opts, providers.PreparedRequest{}, decision, httptest.NewRecorder())
	require.NoError(t, err)
	assert.NotContains(t, target.prep.Headers.Get("anthropic-beta"), "context-1m")
	assert.NotEqual(t, "2099-01-01", target.prep.Headers.Get("anthropic-version"))
	assert.Equal(t, "context-1m-2025-08-07", headers.Get("anthropic-beta"))
}

func TestWithoutCodexFundingForGeminiCrossFormatSuppressesCodexOnlyForAntigravity(t *testing.T) {
	antigravity := requestcontext.WithClientIdentity(context.Background(), requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppAntigravity})
	antigravity = withoutCodexFundingForGeminiCrossFormat(antigravity)
	assert.True(t, credentials.CodexSubscriptionSuppressed(antigravity))
	assert.True(t, credentials.CodexChatEndpoint(antigravity), "managed Codex pool leases must be skipped too")

	geminiCLI := requestcontext.WithClientIdentity(context.Background(), requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppGeminiCLI})
	geminiCLI = withoutCodexFundingForGeminiCrossFormat(geminiCLI)
	assert.False(t, credentials.CodexSubscriptionSuppressed(geminiCLI))
	assert.False(t, credentials.CodexChatEndpoint(geminiCLI))
}
