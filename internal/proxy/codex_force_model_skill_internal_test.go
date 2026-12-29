package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

// The Codex force-model skill ends its turn once emit.sh prints the
// directive. Dispatching that turn hands the model a tool output the router
// has already emptied, and a model that obeys the skill returns no text, which
// the empty-completion guard turns into a retried 502.
func TestCodexForceModelSkillToolResultIsAnsweredByRouter(t *testing.T) {
	store := &recordingPinStore{}
	upstream := &codexTitleProvider{}
	svc := withHMMPorts(NewService(&codexTitleRouter{}, dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: upstream}),
		nil, store, false, providers.ProviderOpenAI, "gpt-6.1-sol", nil))

	ctx := context.WithValue(context.Background(), ClientIdentityContextKey{}, ClientIdentity{ClientApp: requestcontext.ClientAppCodex})
	ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, uuid.New().String())
	ctx = context.WithValue(ctx, requestcontext.APIKeyIDContextKey{}, "synthetic-api-key")
	body := []byte(`{"model":"gpt-6.1-sol","stream":true,"input":[` +
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"$force-model gpt-6-astra xhigh"}]},` +
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"<skill>\n<name>force-model</name>\nrun emit.sh\n</skill>"}]},` +
		`{"type":"custom_tool_call","call_id":"call_skill","name":"exec","input":"/home/dev/.codex/skills/force-model/scripts/emit.sh 'gpt-6-astra xhigh'"},` +
		`{"type":"custom_tool_call_output","call_id":"call_skill","output":[{"type":"input_text","text":"Script completed\nOutput:\n"},{"type":"input_text","text":" /force-model gpt-6-astra xhigh\n"}]}]}`)
	rec := httptest.NewRecorder()

	require.NoError(t, svc.ProxyOpenAIResponses(ctx, body, rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)))

	assert.Empty(t, upstream.models, "the skill's directive turn must not dispatch a model call")
	require.NotEmpty(t, store.upserts, "pin written")
	assert.Equal(t, forceModelSessionRole, store.upserts[0].Role)
	assert.Equal(t, "gpt-6-astra", store.upserts[0].Model)
	assert.Equal(t, "xhigh", store.upserts[0].Effort)
	assert.Contains(t, rec.Body.String(), "force-model applied: gpt-6-astra")
}

func TestDevinDesktopForceModelSkillGolden(t *testing.T) {
	store := &recordingPinStore{}
	upstream := &codexTitleProvider{}
	svc := withHMMPorts(NewService(&codexTitleRouter{}, dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: upstream}),
		nil, store, false, providers.ProviderOpenAI, "gpt-6.1-sol", nil))

	ctx := context.WithValue(context.Background(), ClientIdentityContextKey{}, ClientIdentity{ClientApp: requestcontext.ClientAppDevinDesktop})
	ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, uuid.New().String())
	ctx = context.WithValue(ctx, requestcontext.APIKeyIDContextKey{}, "synthetic-api-key")
	body := []byte(`{"model":"gpt-6.1-sol","stream":true,"input":[
		{"role":"user","content":"<!-- weave-router managed fm skill -->\nRun the script. gpt-6-astra xhigh"},
		{"type":"function_call","call_id":"call_skill","name":"exec","arguments":"{\"command\":\"/home/dev/.codex/skills/fm/scripts/emit.sh 'gpt-6-astra xhigh'\"}"},
		{"type":"function_call_output","call_id":"call_skill","output":"Output from command in shell abc123:\n /force-model gpt-6-astra xhigh\n\n\nExit code: 0"}
	]}`)
	rec := httptest.NewRecorder()
	require.NoError(t, svc.ProxyOpenAIResponses(ctx, body, rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)))
	require.Len(t, store.upserts, 1)
	assert.Equal(t, forceModelSessionRole, store.upserts[0].Role)
	assert.Equal(t, "gpt-6-astra", store.upserts[0].Model)
	assert.Equal(t, "xhigh", store.upserts[0].Effort)
	assert.Empty(t, upstream.models)
	assert.Contains(t, rec.Body.String(), "force-model applied: gpt-6-astra")
}

func TestDevinDesktopForceModelOpus(t *testing.T) {
	store := &recordingPinStore{}
	upstream := &codexTitleProvider{}
	svc := withHMMPorts(NewService(&codexTitleRouter{}, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: upstream}),
		nil, store, false, providers.ProviderAnthropic, "claude-haiku-5-5", nil))
	ctx := context.WithValue(context.Background(), ClientIdentityContextKey{}, ClientIdentity{ClientApp: requestcontext.ClientAppDevinDesktop})
	ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, uuid.New().String())
	ctx = context.WithValue(ctx, requestcontext.APIKeyIDContextKey{}, "synthetic-api-key")
	body := []byte(`{"model":"claude-fable-5-2","stream":true,"input":[
		{"role":"user","content":"<!-- weave-router managed force-model skill -->\nRun the script. opus"},
		{"role":"user","content":"<available_skills>fm</available_skills>"},
		{"role":"assistant","content":"Running the command"},
		{"type":"function_call","call_id":"call_skill","name":"exec","arguments":"{\"command\":\"/home/dev/.codex/skills/force-model/scripts/emit.sh opus\"}"},
		{"type":"function_call_output","call_id":"call_skill","output":"Output from command in shell def456:\n /force-model opus\n\n\nExit code: 0"},
		{"role":"user","content":"<available_skills>fm</available_skills>"}
	]}`)
	rec := httptest.NewRecorder()
	require.NoError(t, svc.ProxyOpenAIResponses(ctx, body, rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)))
	require.Len(t, store.upserts, 1)
	assert.Equal(t, forceModelSessionRole, store.upserts[0].Role)
	assert.Contains(t, store.upserts[0].Model, "claude-opus-")
	assert.Empty(t, upstream.models)
	assert.Contains(t, rec.Body.String(), "force-model applied: claude-opus-")
}
