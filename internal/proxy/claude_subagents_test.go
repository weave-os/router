package proxy

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/requestcontext"
)

func TestClaudeWeaveSubagents(t *testing.T) {
	h := standInHMMHarness()
	h.svc.pinStore = newForceModelMapStore()
	chat := func(session string) context.Context {
		identity := requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppClaudeCode, SessionID: session}
		return context.WithValue(auth.WithClientModelPassthrough(h.ctx), ClientIdentityContextKey{}, identity)
	}
	ctx := chat("parent")
	sendCommand := func(action, ack string) {
		t.Helper()
		body := fmt.Sprintf(`{"model":"claude-sonnet-4-5","max_tokens":1024,"stream":true,"messages":[{"role":"user","content":[{"type":"text","text":"<command-message>weave-subagents</command-message>\n<command-name>/weave-subagents</command-name>\n<command-args>%s</command-args>\n"},{"type":"text","text":"/weave-subagents %s\n"}]}]}`, action, action)
		before := len(h.upstream.decisions)
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", nil)
		require.NoError(t, h.svc.ProxyMessages(ctx, []byte(body), rec, req))
		require.Contains(t, rec.Body.String(), ack)
		require.Len(t, h.upstream.decisions, before)
	}
	expectPicker := func(ctx context.Context, shape standInShape, model string) {
		t.Helper()
		requireStandInPassthrough(t, h.send(t, ctx, standInBody(shape, model), nil), model)
	}
	expectAutomatic := func(shape standInShape, model string) {
		t.Helper()
		out := h.send(t, ctx, standInBody(shape, model), nil)
		require.Equal(t, standInRouted, out.decision.Model)
		require.Positive(t, out.routerCalls)
	}
	expectPicker(ctx, standInBillingMarker, standInForced)
	sendCommand("on", "weave-subagents on")
	expectPicker(ctx, standInMainLoop, standInForced)
	expectAutomatic(standInBillingMarker, standInForced)
	expectPicker(ctx, standInMainLoop, standInHardPin)
	expectAutomatic(standInMetadata, standInHardPin)
	h.svc.WithSubAgentOverride("anthropic", standInOpus)
	child := h.send(t, ctx, standInBody(standInMainLoop, standInForced), http.Header{"X-Claude-Code-Agent-Id": {"child"}})
	require.Equal(t, standInOpus, child.decision.Model)
	h.svc.WithSubAgentOverride("", "")
	auto := h.send(t, auth.WithoutClientModelPassthrough(ctx), standInBody(standInMainLoop, "weave-auto"), nil)
	require.False(t, callerModelPassthroughActive(auto.ctx))
	require.Positive(t, auto.routerCalls)
	expectPicker(chat("different"), standInBillingMarker, standInForced)
	sendCommand("invalid", "Use /weave-subagents")
	sendCommand("off", "weave-subagents off")
	expectPicker(ctx, standInBillingMarker, standInForced)
}

func TestClaudeWeaveSubagentsRestrictedPolicy(t *testing.T) {
	for _, policy := range []string{"assigned", "passthrough", "blind"} {
		t.Run(policy, func(t *testing.T) {
			h := standInHMMHarness()
			store := newForceModelMapStore()
			h.svc.pinStore = store
			identity := requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppClaudeCode, SessionID: "parent"}
			ctx := context.WithValue(auth.WithClientModelPassthrough(h.ctx), ClientIdentityContextKey{}, identity)
			var restricted context.Context
			switch policy {
			case "assigned":
				restricted = auth.WithRoutingPolicy(ctx, auth.RoutingPolicy{Mode: auth.RoutingPolicyAssigned, Revision: 1})
			case "passthrough":
				restricted = auth.WithRoutingPolicy(ctx, auth.RoutingPolicy{Mode: auth.RoutingPolicyPassthrough, Revision: 1})
			case "blind":
				restricted = context.WithValue(ctx, auth.BlindExperimentContextKey{}, auth.BlindExperimentState{Active: true, Arm: auth.BlindExperimentArmPassthrough})
			}
			send := func(ctx context.Context, commandText string) string {
				t.Helper()
				body := fmt.Sprintf(`{"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[{"role":"user","content":%q}]}`, commandText)
				rec := httptest.NewRecorder()
				req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", nil)
				require.NoError(t, h.svc.ProxyMessages(ctx, []byte(body), rec, req))
				require.Empty(t, h.upstream.decisions)
				return rec.Body.String()
			}
			require.Contains(t, send(ctx, "/fm "+standInForced), "force-model applied")
			before := maps.Clone(store.pins)
			require.NotEmpty(t, before)
			require.Contains(t, send(restricted, "/weave-subagents on"), "routing policy")
			require.Equal(t, before, store.pins)
			require.Contains(t, send(ctx, "/weave-subagents on"), "weave-subagents on")
			require.Contains(t, send(restricted, "/weave-subagents off"), "Normal routing restored")
		})
	}
}
