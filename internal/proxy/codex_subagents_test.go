package proxy_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/dispatch"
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
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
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
		a        = "gpt-5.6-sol"
		b        = "gpt-6-sol"
		auto     = "gpt-5.6-luna"
		prompt   = `{"type":"message","role":"user","content":"review this change"}`
		switched = codexModelSwitchInput + "," + prompt
	)
	check := func(session, model, input string, child bool, want string) {
		t.Helper()
		before := scorer.routeCalls
		rec := send(session, model, input, child)
		require.Equal(t, want, rec.Header().Get(requestcontext.HeaderRouterModel), rec.Body.String())
		require.Equal(t, want == auto, scorer.routeCalls > before)
		if want != auto {
			require.Equal(t, "high", gjson.GetBytes(provider.proxyBodies[len(provider.proxyBodies)-1], "reasoning.effort").String())
		}
	}
	command := func(cmd, ack string) {
		t.Helper()
		input := `{"type":"message","role":"user","content":"` + cmd + `"}`
		if strings.Contains(cmd, "weave-subagents") {
			input += `,{"type":"message","role":"user","content":[{"type":"input_text","text":"<skill>\n<name>weave-subagents</name>\n<path>/x/skills/weave-subagents/SKILL.md</path>\n</skill>"}]}`
		}
		before := len(provider.proxyBodies)
		rec := send("chat", a, input, false)
		require.Len(t, provider.proxyBodies, before)
		require.Contains(t, rec.Body.String(), ack)
	}
	check("chat", a, switched, true, a)
	command("$force-parent gpt-5.6-sol", "force-parent applied")
	command("[$weave-subagents](/x/skills/weave-subagents/SKILL.md) on", "weave-subagents on")
	check("chat", a, prompt, false, a)
	check("chat", a, prompt, true, auto)
	check("chat", b, switched, false, b)
	check("chat", b, switched, true, auto)
	check("chat", proxy.CodexAutomaticModel, switched, false, auto)
	check("chat", b, `{"type":"message","role":"user","content":"compacted summary"}`, false, b)
	check("chat", b, switched+`,{"type":"agent_message","author":"/root/reviewer","recipient":"/root/reviewer/checker","content":[{"type":"input_text","text":"check"}]}`, false, auto)
	check("other", b, switched, true, b)
	command("$weave-subagents invalid", "Use $weave-subagents")
	check("chat", b, switched, true, auto)
	command("$weave-subagents off", "weave-subagents off")
	check("chat", b, switched, true, b)
	command("$weave-subagents on", "weave-subagents on")
	command("$fm gpt-6-sol", "force-model applied")
	command("$weave-subagents off", "Already off")
	check("chat", proxy.CodexAutomaticModel, prompt, true, b)
	command("$weave-subagents on", "weave-subagents on")
	check("chat", proxy.CodexAutomaticModel, prompt, true, auto)
	command("$ufm", "force-model cleared")
	check("chat", b, switched, true, b)
}
