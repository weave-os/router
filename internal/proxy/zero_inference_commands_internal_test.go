package proxy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

type panicOnCallProvider struct {
	calls atomic.Int64
}

func (p *panicOnCallProvider) Proxy(_ context.Context, _ router.Decision, _ providers.PreparedRequest, _ http.ResponseWriter, _ *http.Request) error {
	p.calls.Add(1)
	panic("upstream LLM provider Proxy must not be called for router commands")
}

func (p *panicOnCallProvider) Passthrough(_ context.Context, _ providers.PreparedRequest, _ http.ResponseWriter, _ *http.Request) error {
	p.calls.Add(1)
	panic("upstream LLM provider Passthrough must not be called for router commands")
}

// Verifies that every prompt-intercepted router command in both Claude Code
// (Anthropic Messages, `/` sigil) and Codex (OpenAI Responses, `$` sigil with
// trailing `<skill>` attachment) is answered synthetically by the proxy with
// zero upstream LLM inference calls.
func TestAllRouterPromptCommandsUseZeroUpstreamInference(t *testing.T) {
	upstream := &panicOnCallProvider{}
	store := newForceModelMapStore()
	svc := withHMMPorts(NewService(
		nil,
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: upstream}),
		nil,
		store,
		false,
		providers.ProviderAnthropic,
		"claude-haiku-4-5",
		nil,
	)).WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic))

	claudeCommands := []struct {
		prompt string
		kind   translate.CommandKind
	}{
		{"/force-model opus", translate.CommandForceModel},
		{"/fm opus:high", translate.CommandForceModel},
		{"/force-parent opus", translate.CommandForceModel},
		{"/unforce-model", translate.CommandForceModel},
		{"/ufm", translate.CommandForceModel},
		{"/router-feedback + great", translate.CommandRouterFeedback},
		{"/rf-", translate.CommandRouterFeedback},
		{"/router-session", translate.CommandRouterSession},
		{"/list-models", translate.CommandListModels},
		{"/router-help", translate.CommandRouterHelp},
	}

	codexCommands := []struct {
		prompt    string
		skillName string
		kind      translate.CommandKind
	}{
		{"$force-model opus", "force-model", translate.CommandForceModel},
		{"$fm opus:high", "fm", translate.CommandForceModel},
		{"$force-parent opus", "force-parent", translate.CommandForceModel},
		{"$unforce-model", "unforce-model", translate.CommandForceModel},
		{"$ufm", "ufm", translate.CommandForceModel},
		{"$router-feedback + great", "router-feedback", translate.CommandRouterFeedback},
		{"$rf-", "rf", translate.CommandRouterFeedback},
		{"$router-session", "router-session", translate.CommandRouterSession},
		{"$list-models", "list-models", translate.CommandListModels},
		{"$router-help", "router-help", translate.CommandRouterHelp},
	}

	baseCtx := context.WithValue(context.Background(), requestcontext.InstallationIDContextKey{}, uuid.NewString())
	baseCtx = context.WithValue(baseCtx, requestcontext.APIKeyIDContextKey{}, "synthetic-key")

	for _, tc := range claudeCommands {
		t.Run("claude/"+tc.prompt, func(t *testing.T) {
			ctx := context.WithValue(baseCtx, ClientIdentityContextKey{}, ClientIdentity{
				ClientApp: requestcontext.ClientAppClaudeCode,
				SessionID: "claude-zero-llm-session",
			})
			body, err := json.Marshal(map[string]any{
				"model":      "claude-opus-4-8",
				"max_tokens": 100,
				"stream":     true,
				"messages":   []map[string]string{{"role": "user", "content": tc.prompt}},
			})
			require.NoError(t, err)
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", nil)
			require.NoError(t, svc.ProxyMessages(ctx, body, rec, req))
			assert.Equal(t, http.StatusOK, rec.Code)
			outcome := readCommandOutcome(t, rec)
			assert.Equal(t, tc.kind, outcome.Command)
			assert.Zero(t, upstream.calls.Load(), "command %q must not call upstream LLM", tc.prompt)
		})
	}

	for _, tc := range codexCommands {
		t.Run("codex/"+tc.prompt, func(t *testing.T) {
			ctx := context.WithValue(baseCtx, ClientIdentityContextKey{}, ClientIdentity{
				ClientApp: requestcontext.ClientAppCodex,
				SessionID: "codex-zero-llm-session",
			})
			skillBlob := "<skill>\n<name>" + tc.skillName + "</name>\n</skill>"
			body, err := json.Marshal(map[string]any{
				"model":  "gpt-5.6-sol",
				"stream": true,
				"input": []map[string]string{
					{"role": "user", "content": tc.prompt},
					{"role": "user", "content": skillBlob},
				},
			})
			require.NoError(t, err)
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", nil)
			require.NoError(t, svc.ProxyOpenAIResponses(ctx, body, rec, req))
			assert.Equal(t, http.StatusOK, rec.Code)
			outcome := readCommandOutcome(t, rec)
			assert.Equal(t, tc.kind, outcome.Command)
			assert.Zero(t, upstream.calls.Load(), "command %q must not call upstream LLM", tc.prompt)
		})
	}
}
