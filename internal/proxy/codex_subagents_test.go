package proxy_test

import (
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/sessionpin"
)

func TestCodexWeaveSubagents(t *testing.T) {
	provider := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp_1","object":"response","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}]}`)
	}}
	scorer := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-luna", Reason: "fresh"}}
	store := &forceControlPinStore{fakePinStore: newFakePinStore(), control: map[string]sessionpin.Pin{}}
	svc := proxy.WithStrategyPorts(proxy.NewService(scorer, dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: provider}), nil, store, false, providers.ProviderOpenAI, "gpt-5.6-sol", nil), hmm.ServingPorts())
	base := auth.WithClientModelPassthrough(authedCtx(uuid.NewString()))
	send := func(session, model, input string, child bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(base, http.MethodPost, "/v1/responses", nil)
		req.Header.Set("X-App", "codex")
		req.Header.Set("Session-Id", session)
		req.Header.Set("Thread-Id", session)
		req.Header.Set(requestcontext.CodexNativeModelPinHeader, "1")
		req.Header.Set(ingress.CodexModelCatalogHeader, "1")
		if child {
			req.Header.Set("Thread-Id", "child")
			req.Header.Set("X-OpenAI-Subagent", "collab_spawn")
			req.Header.Set("X-Codex-Parent-Thread-Id", session)
		}
		ctx := context.WithValue(base, proxy.ClientIdentityContextKey{}, requestcontext.ClientIdentityFromHeaders(req.Header))
		rec := httptest.NewRecorder()
		body := []byte(`{"model":"` + model + `","input":[` + input + `],"reasoning":{"effort":"high"}}`)
		require.NoError(t, svc.ProxyOpenAIResponses(ctx, body, rec, req))
		return rec
	}
	const (
		parentModel = "gpt-5.6-sol"
		pickedModel = "gpt-6-sol"
		auto        = "gpt-5.6-luna"
		prompt      = `{"type":"message","role":"user","content":"review this change"}`
		switched    = codexModelSwitchInput + "," + prompt
	)
	expectRoutedModel := func(session, model, input string, child bool, want string) {
		t.Helper()
		before := scorer.routeCalls
		rec := send(session, model, input, child)
		require.Equal(t, want, rec.Header().Get(requestcontext.HeaderRouterModel), rec.Body.String())
		require.Equal(t, want == auto, scorer.routeCalls > before)
		if want != auto {
			require.Equal(t, "high", gjson.GetBytes(provider.proxyBodies[len(provider.proxyBodies)-1], "reasoning.effort").String())
		}
	}
	sendCommand := func(cmd, ack string) {
		t.Helper()
		input := `{"type":"message","role":"user","content":"` + cmd + `"}`
		if strings.Contains(cmd, "weave-subagents") {
			input += `,{"type":"message","role":"user","content":[{"type":"input_text","text":"<skill>\n<name>weave-subagents</name>\n<path>/x/skills/weave-subagents/SKILL.md</path>\n</skill>"}]}`
		}
		before := len(provider.proxyBodies)
		rec := send("chat", parentModel, input, false)
		require.Len(t, provider.proxyBodies, before)
		require.Contains(t, rec.Body.String(), ack)
	}
	expectRoutedModel("chat", parentModel, switched, true, parentModel)
	sendCommand("$force-parent gpt-5.6-sol", "force-parent applied")
	sendCommand("[$weave-subagents](/x/skills/weave-subagents/SKILL.md) on", "weave-subagents on")
	expectRoutedModel("chat", parentModel, prompt, false, parentModel)
	expectRoutedModel("chat", parentModel, prompt, true, auto)
	expectRoutedModel("chat", pickedModel, switched, false, pickedModel)
	expectRoutedModel("chat", pickedModel, switched, true, auto)
	expectRoutedModel("chat", proxy.CodexAutomaticModel, switched, false, auto)
	expectRoutedModel("chat", pickedModel, `{"type":"message","role":"user","content":"compacted summary"}`, false, pickedModel)
	expectRoutedModel("chat", pickedModel, switched+`,{"type":"agent_message","author":"/root/reviewer","recipient":"/root/reviewer/checker","content":[{"type":"input_text","text":"check"}]}`, false, auto)
	expectRoutedModel("other", pickedModel, switched, true, pickedModel)
	sendCommand("$weave-subagents invalid", "Use $weave-subagents")
	expectRoutedModel("chat", pickedModel, switched, true, auto)
	sendCommand("$weave-subagents off", "weave-subagents off")
	expectRoutedModel("chat", pickedModel, switched, true, pickedModel)
	sendCommand("$weave-subagents on", "weave-subagents on")
	sendCommand("$fm gpt-6-sol", "force-model applied")
	sendCommand("$weave-subagents off", "Already off")
	expectRoutedModel("chat", proxy.CodexAutomaticModel, prompt, true, pickedModel)
	sendCommand("$weave-subagents on", "weave-subagents on")
	expectRoutedModel("chat", proxy.CodexAutomaticModel, prompt, true, auto)
	svc.WithSubAgentOverride(providers.ProviderOpenAI, "gpt-5.4")
	require.Equal(t, "gpt-5.4", send("chat", pickedModel, prompt, true).Header().Get(requestcontext.HeaderRouterModel))
	svc.WithSubAgentOverride("", "")
	sendCommand("$ufm", "force-model cleared")
	expectRoutedModel("chat", pickedModel, switched, true, pickedModel)
	unrestricted := base
	sendCommand("$fm gpt-6-sol", "force-model applied")
	before := maps.Clone(store.control)
	for _, restricted := range []context.Context{
		auth.WithRoutingPolicy(unrestricted, auth.RoutingPolicy{Mode: auth.RoutingPolicyAssigned, Revision: 1}),
		auth.WithRoutingPolicy(unrestricted, auth.RoutingPolicy{Mode: auth.RoutingPolicyPassthrough, Revision: 1}),
		context.WithValue(unrestricted, auth.BlindExperimentContextKey{}, auth.BlindExperimentState{Active: true, Arm: auth.BlindExperimentArmPassthrough}),
	} {
		base = restricted
		sendCommand("$weave-subagents on", "routing policy")
		require.Equal(t, before, store.control)
		sendCommand("$weave-subagents off", "Already off")
	}
	base = flags.WithOverrides(unrestricted, flags.Overrides{Bools: map[flags.Key]bool{flags.KeySessionPinEnabled: false}})
	sendCommand("$weave-subagents on", "session storage enabled")
}
