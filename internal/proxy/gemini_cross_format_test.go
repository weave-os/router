package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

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

func TestGeminiAttemptTargetSendsOpenAIReasoningToolTurnsToResponses(t *testing.T) {
	env, err := translate.ParseGemini([]byte(`{"stream":true,"contents":[{"role":"user","parts":[{"text":"plan"}]},{"role":"model","parts":[{"functionCall":{"name":"update_steps","args":{"steps":["read"]}}}]},{"role":"user","parts":[{"functionResponse":{"name":"update_steps","response":{"ok":true,"count":1}}}]}],"generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH"}},"tools":[{"functionDeclarations":[{"name":"update_steps","parameters":{"type":"OBJECT","properties":{"steps":{"type":"ARRAY","maxItems":"12","items":{"type":"STRING"}}}}}]}]}`))
	require.NoError(t, err)
	decision := router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-6.2-sol"}
	opts := translate.EmitOptions{TargetModel: decision.Model, TargetProvider: decision.Provider, Capabilities: router.Lookup(decision.Model)}
	sink := httptest.NewRecorder()

	target, err := geminiAttemptTargetFor(env, http.Header{}, opts, providers.PreparedRequest{}, decision, sink)
	require.NoError(t, err)
	require.Equal(t, providers.EndpointResponses, target.prep.Endpoint)
	assert.Equal(t, "high", gjson.GetBytes(target.prep.Body, "reasoning.effort").String())
	assert.Equal(t, "update_steps", gjson.GetBytes(target.prep.Body, "tools.0.name").String())
	assert.Contains(t, gjson.GetBytes(target.prep.Body, "tools.0.parameters.properties.steps.description").String(), "(maxItems: 12)", "strict Responses schemas carry the numbered limit in the description")
	output := gjson.GetBytes(target.prep.Body, `input.#(type=="function_call_output").output`)
	assert.JSONEq(t, `{"ok":true,"count":1}`, output.String(), "structured tool results reach the model")
	assert.False(t, gjson.GetBytes(target.prep.Body, "messages").Exists())

	target.upstream.Header().Set("Content-Type", "text/event-stream")
	target.upstream.WriteHeader(http.StatusOK)
	_, err = target.upstream.Write([]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\",\"model\":\"gpt-6.2-sol\"}}\n\n" +
		"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"router gpt ok\"}\n\n" +
		"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"usage\":{\"input_tokens\":3,\"output_tokens\":4}}}\n\n"))
	require.NoError(t, err)
	require.NoError(t, target.finalize())
	assert.Contains(t, sink.Body.String(), `"text":"router gpt ok"`)
}

func TestGeminiAttemptTargetKeepsNonReasoningOpenAITurnsOnChat(t *testing.T) {
	env, err := translate.ParseGemini([]byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	require.NoError(t, err)
	decision := router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-6.2-sol"}
	opts := translate.EmitOptions{TargetModel: decision.Model, TargetProvider: decision.Provider, Capabilities: router.Lookup(decision.Model)}

	target, err := geminiAttemptTargetFor(env, http.Header{}, opts, providers.PreparedRequest{}, decision, httptest.NewRecorder())
	require.NoError(t, err)
	assert.NotEqual(t, providers.EndpointResponses, target.prep.Endpoint)
	assert.True(t, gjson.GetBytes(target.prep.Body, "messages").Exists())
}
