package proxy_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"
)

const forceModelPromptTools = `"stream":true,"tools":[{"name":"Bash","input_schema":{"type":"object"}}],"max_tokens":4096`

func anthropicStreamProvider() *fakeProvider {
	return &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-opus-5-5\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":5,\"output_tokens\":1}}}\n\n"))
		_, _ = w.Write([]byte("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n"))
		_, _ = w.Write([]byte("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	}}
}

func forceModelPromptSvc(upstream *fakeProvider) (*proxy.Service, *fakeRouter, *fakePinStore) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", Reason: "cluster"}}
	svc := proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: upstream}), nil, store, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts())
	return svc, fr, store
}

func sendMessages(t *testing.T, svc *proxy.Service, body string) *httptest.ResponseRecorder {
	t.Helper()
	ctx := authedCtx(uuid.New().String())
	ctx = requestcontext.WithClientIdentity(ctx, requestcontext.ClientIdentity{
		ClientApp: requestcontext.ClientAppClaudeCode, SessionID: "ses-force-model-next-line",
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), rec, req))
	return rec
}

// docs/CONFIGURATION.md promises that a prompt on the line after /force-model is
// served in the same turn. The parser strips the command and keeps the prompt,
// so the turn must continue on the newly pinned model instead of ending on the
// synthetic acknowledgment and silently dropping the prompt.
func TestService_ForceModelNextLinePromptContinuesOnPinnedModel(t *testing.T) {
	upstream := anthropicStreamProvider()
	svc, fr, store := forceModelPromptSvc(upstream)

	body := `{"model":"claude-opus-4-7",` + forceModelPromptTools + `,"messages":[{"role":"user","content":"/force-model claude-opus-5-5\nnow fix the failing test"}]}`
	rec := sendMessages(t, svc, body)

	assert.Equal(t, 0, fr.routeCalls, "the forced pin serves the turn, not the scorer")
	require.Len(t, upstream.proxyBodies, 1, "the prompt must reach the upstream exactly once")
	assert.Equal(t, "claude-opus-5-5", rec.Header().Get(requestcontext.HeaderRouterModel))
	assert.Equal(t, "claude-opus-5-5", gjson.GetBytes(upstream.proxyBodies[0], "model").String(),
		"the prompt is served on the model the command pinned")
	assert.Equal(t, "now fix the failing test", gjson.GetBytes(upstream.proxyBodies[0], "messages.0.content.0.text").String())
	assert.NotContains(t, string(upstream.proxyBodies[0]), "/force-model", "the command line never reaches the model")

	require.NotEmpty(t, store.upserts)
	forced := store.upserts[0]
	assert.Equal(t, routingpolicy.ForceModelSessionRole, forced.Role)
	assert.Equal(t, "claude-opus-5-5", forced.Model)
	assert.Equal(t, providers.ProviderAnthropic, forced.Provider)
	assert.Contains(t, rec.Body.String(), "pinned by force-model",
		"the ack surfaces as a routing notice, not a standalone reply")
	assert.NotContains(t, rec.Body.String(), "force-model applied",
		"a continuing turn is answered by the model, not by a synthetic ack")
}

// A command with nothing after it has no turn to continue: the pin is written
// and the user gets the synthetic acknowledgment, still with zero upstream calls.
func TestService_ForceModelWithoutPromptOnlyAcknowledges(t *testing.T) {
	upstream := anthropicStreamProvider()
	svc, _, store := forceModelPromptSvc(upstream)

	body := `{"model":"claude-opus-4-7",` + forceModelPromptTools + `,"messages":[{"role":"user","content":"/force-model claude-opus-5-5"}]}`
	rec := sendMessages(t, svc, body)

	assert.Empty(t, upstream.proxyBodies, "a bare command must not call the upstream")
	require.Len(t, store.upserts, 1)
	assert.Equal(t, "claude-opus-5-5", store.upserts[0].Model)
	assert.Contains(t, rec.Body.String(), "force-model applied: claude-opus-5-5")
}

// A rejected model name still answers with the rejection and stops the turn,
// rather than sending the prompt to automatic routing without telling the user.
func TestService_ForceModelRejectedWithPromptStopsTurn(t *testing.T) {
	upstream := anthropicStreamProvider()
	svc, fr, store := forceModelPromptSvc(upstream)

	body := `{"model":"claude-opus-4-7",` + forceModelPromptTools + `,"messages":[{"role":"user","content":"/force-model opsu\nfix the test"}]}`
	rec := sendMessages(t, svc, body)

	assert.Empty(t, store.upserts)
	assert.Zero(t, fr.routeCalls)
	assert.Empty(t, upstream.proxyBodies)
	assert.Contains(t, rec.Body.String(), "isn't a recognized model")
}

// /unforce-model keeps its acknowledgement even with text after it.
func TestService_UnforceModelWithPromptOnlyAcknowledges(t *testing.T) {
	upstream := anthropicStreamProvider()
	svc, fr, store := forceModelPromptSvc(upstream)

	body := `{"model":"claude-opus-4-7",` + forceModelPromptTools + `,"messages":[{"role":"user","content":"/unforce-model\nfix the test"}]}`
	rec := sendMessages(t, svc, body)

	require.Len(t, store.upserts, 1)
	assert.Equal(t, "user_unforced", store.upserts[0].Reason)
	assert.Empty(t, store.upserts[0].Model)
	assert.Zero(t, fr.routeCalls)
	assert.Empty(t, upstream.proxyBodies)
	assert.Contains(t, rec.Body.String(), "force-model cleared")
}

// Generic Responses clients resend the original user message on every tool
// turn after a next-line prompt; the command line must stay out of it.
func TestService_GenericResponsesToolTurnKeepsForceModelLineOut(t *testing.T) {
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-4o", Reason: "cluster"}}
	openAIProvider := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"resp_2","object":"response","status":"completed","model":"gpt-5","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}]}`))
	}}
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{Provider: providers.ProviderOpenAI, Model: "gpt-5", Reason: translate.ReasonUserForceModel, PinnedUntil: time.Now().Add(time.Hour)}
	svc := proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{
		providers.ProviderAnthropic: &fakeProvider{},
		providers.ProviderOpenAI:    openAIProvider,
	}), nil, store, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts())

	body := `{"model":"auto","input":[
		{"type":"message","role":"user","content":[{"type":"input_text","text":"/force-model gpt-5\nlist the files"}]},
		{"type":"function_call","call_id":"c1","name":"ls","arguments":"{}"},
		{"type":"function_call_output","call_id":"c1","output":"a.txt"}]}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader(""))
	require.NoError(t, svc.ProxyOpenAIResponses(authedCtx(uuid.New().String()), []byte(body), rec, req))

	require.Len(t, openAIProvider.proxyBodies, 1)
	served := string(openAIProvider.proxyBodies[0])
	assert.Equal(t, "gpt-5", gjson.Get(served, "model").String(), "the tool turn stays on the forced model")
	assert.Zero(t, fr.routeCalls)
	assert.Contains(t, served, "list the files")
	assert.NotContains(t, served, "/force-model")
}
