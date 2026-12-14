package proxy_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/subscriptions"
)

// goldenCodexForceAnthropicCommand is the Codex turn that pins the session to
// a Claude model with /force-model.
const goldenCodexForceAnthropicCommand = `{"model":"auto","stream":true,` +
	`"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"/force-model ` + goldenAnthropicModel + `"}]}]}`

// goldenCodexReadableTextOpaqueHistoryTurn continues the agent turn after a
// sub-agent reply that carries readable text beside its encrypted payload.
const goldenCodexReadableTextOpaqueHistoryTurn = goldenCodexToolTurnPrefix + `,` +
	`{"type":"agent_message","author":"/root/child","recipient":"/root","content":[{"type":"input_text","text":"child finished: tests pass"},{"type":"encrypted_content","encrypted_content":"opaque"}]}]}`

// goldenCodexForceParentAnthropicCommand pins the parent thread of the same
// agent turn to a Claude model with /force-parent.
const goldenCodexForceParentAnthropicCommand = goldenCodexToolTurnPrefix + `,` +
	`{"type":"message","role":"user","content":[{"type":"input_text","text":"/force-parent ` + goldenAnthropicModel + `"}]}]}`

func withHealthyCodexSeatAndClaudeSeat(svc *proxy.Service, h *goldenHarness) *proxy.Service {
	return svc.WithUsageObserver(usage.NewObserver([]byte("golden-salt"), 10*time.Minute, h.clock.Now)).
		WithManagedSubscriptions(goldenProviderPools{
			subscriptions.ProviderCodex:  newGoldenSubscriptionPool(h.clock.Now, "codex-seat"),
			subscriptions.ProviderClaude: newGoldenSubscriptionPool(h.clock.Now, "claude-seat"),
		})
}

func goldenCodexPlanHealthyClaudeSeatCtx(ctx context.Context) context.Context {
	models := []string{goldenCodexModel, goldenAnthropicModel}
	ctx = goldenCodexCtx(ctx)
	ctx = requestcontext.WithClientIdentity(ctx, requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppCodex, SessionID: "golden-codex-forced-session"})
	ctx = proxy.WithSubscriptionStateModels(ctx, models, models)
	ctx = credentials.WithManagedSubscriptionCandidates(ctx, []*auth.SubscriptionAccount{
		{ID: "codex-seat", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateActive},
		{ID: "claude-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateActive},
	})
	return credentials.WithManagedSubscriptionUsage(ctx)
}

func goldenCodexForcedOpaqueHistoryScenario(name string, requests ...goldenRequest) goldenScenario {
	return goldenScenario{
		name: ingressResponses + "_stream_" + name, ingress: ingressResponses,
		decisions: []router.Decision{decision(providers.ProviderOpenAI, goldenCodexModel)},
		upstreams: map[string][]goldenStep{
			providers.ProviderOpenAI:    {goldenResponsesOK("served on openai")},
			providers.ProviderAnthropic: {anthropicOK(true, "served on the forced claude model")},
		},
		requests:  requests,
		configure: withHealthyCodexSeatAndClaudeSeat,
	}
}

// TestForcedClaudeModelServesOpaqueCodexHistory states the invariant: a Codex
// user who forces a model outside the Responses wire family gets that model
// even when the history holds encrypted parts only OpenAI can read, whether
// the force comes from the header or a /force-model session pin, and whether
// or not the caller's own Codex plan is spent.
func TestForcedClaudeModelServesOpaqueCodexHistory(t *testing.T) {
	t.Parallel()
	headers := func(suffix string, forced bool) map[string]string {
		h := goldenCodexSessionHeadersFor(suffix)
		if forced {
			h[requestcontext.ForceModelHeader] = goldenAnthropicModel
		}
		return h
	}
	for _, sc := range []goldenScenario{
		goldenCodexForcedOpaqueHistoryScenario("force_header_serves_encrypted_only_agent_message_on_claude",
			goldenRequest{body: goldenCodexOpaqueHistoryTurn, headers: headers("f0a1", true), decorateContext: goldenCodexPlanHealthyClaudeSeatCtx}),
		goldenCodexForcedOpaqueHistoryScenario("force_header_serves_readable_text_agent_message_on_claude",
			goldenRequest{body: goldenCodexReadableTextOpaqueHistoryTurn, headers: headers("f0a2", true), decorateContext: goldenCodexPlanHealthyClaudeSeatCtx}),
		goldenCodexForcedOpaqueHistoryScenario("force_pin_serves_encrypted_only_agent_message_on_claude",
			goldenRequest{body: goldenCodexForceAnthropicCommand, headers: headers("f0a3", false), decorateContext: goldenCodexPlanHealthyClaudeSeatCtx, noTelemetry: true},
			goldenRequest{body: goldenCodexOpaqueHistoryTurn, headers: headers("f0a3", false), decorateContext: goldenCodexPlanHealthyClaudeSeatCtx, advance: time.Second}),
		goldenCodexForcedOpaqueHistoryScenario("force_parent_pin_serves_encrypted_only_agent_message_on_claude",
			goldenRequest{body: goldenCodexForceParentAnthropicCommand, headers: headers("f0a5", false), decorateContext: goldenCodexPlanHealthyClaudeSeatCtx, noTelemetry: true},
			goldenRequest{body: goldenCodexOpaqueHistoryTurn, headers: headers("f0a5", false), decorateContext: goldenCodexPlanHealthyClaudeSeatCtx, advance: time.Second}),
	} {
		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()
			h := newGoldenHarness(t, sc)
			var served goldenRequestTrace
			for _, req := range sc.requests {
				served = h.serve(t, sc.ingress, req)
			}
			require.Equal(t, http.StatusOK, served.Response.Status, "response: %+v", served.Response.Body)
			require.NotEmpty(t, served.Attempts)
			last := served.Attempts[len(served.Attempts)-1]
			require.Equal(t, providers.ProviderAnthropic, last.Provider, "attempts: %+v", served.Attempts)
			require.Equal(t, "ok", last.Outcome)
		})
	}
}

// TestForcedOpenAIModelKeepsOpaqueCodexHistoryNative states the invariant: a
// force onto a Responses-family model never triggers the lossy conversion, so
// the encrypted history still reaches OpenAI verbatim.
func TestForcedOpenAIModelKeepsOpaqueCodexHistoryNative(t *testing.T) {
	t.Parallel()
	headers := goldenCodexSessionHeadersFor("f0a4")
	headers[requestcontext.ForceModelHeader] = goldenCodexModel
	sc := goldenCodexForcedOpaqueHistoryScenario("force_header_on_openai_keeps_opaque_history_native",
		goldenRequest{body: goldenCodexOpaqueHistoryTurn, headers: headers, decorateContext: goldenCodexPlanHealthyClaudeSeatCtx})
	h := newGoldenHarness(t, sc)
	served := h.serve(t, sc.ingress, sc.requests[0])
	require.Equal(t, http.StatusOK, served.Response.Status, "response: %+v", served.Response.Body)
	last := served.Attempts[len(served.Attempts)-1]
	require.Equal(t, providers.ProviderOpenAI, last.Provider, "attempts: %+v", served.Attempts)
	require.Contains(t, fmt.Sprint(last.Body), "encrypted_content")
}

// TestForceParentPinKeepsOtherThreadOpaqueHistoryNative states the invariant: a
// /force-parent pin that does not apply to the current thread leaves the
// encrypted history native, so automatic routing that prefers Claude still
// cannot leave OpenAI by dropping it.
func TestForceParentPinKeepsOtherThreadOpaqueHistoryNative(t *testing.T) {
	t.Parallel()
	otherThread := strings.Replace(goldenCodexOpaqueHistoryTurn, "fix the failing build", "review the release notes", 1)
	sc := goldenCodexForcedOpaqueHistoryScenario("force_parent_pin_on_other_thread_keeps_opaque_history_native",
		goldenRequest{body: goldenCodexForceParentAnthropicCommand, headers: goldenCodexSessionHeadersFor("f0a6"), decorateContext: goldenCodexPlanHealthyClaudeSeatCtx, noTelemetry: true},
		goldenRequest{body: otherThread, headers: goldenCodexSessionHeadersFor("f0a6"), decorateContext: goldenCodexPlanHealthyClaudeSeatCtx, advance: time.Second})
	sc.decisions = []router.Decision{decision(providers.ProviderAnthropic, goldenAnthropicModel), decision(providers.ProviderOpenAI, goldenCodexModel)}
	h := newGoldenHarness(t, sc)
	h.serve(t, sc.ingress, sc.requests[0])
	served := h.serve(t, sc.ingress, sc.requests[1])
	require.Equal(t, http.StatusOK, served.Response.Status, "response: %+v", served.Response.Body)
	last := served.Attempts[len(served.Attempts)-1]
	require.Equal(t, providers.ProviderOpenAI, last.Provider, "attempts: %+v", served.Attempts)
	require.Contains(t, fmt.Sprint(last.Body), "encrypted_content")
}

// TestAutomaticRoutingServesReadableAgentReplyOnAnyProvider states the
// invariant: a sub-agent reply with a readable header beside its encrypted
// payload does not lock automatic routing to OpenAI. A Claude pick sees the
// header without the payload; an OpenAI pick still gets the payload verbatim.
func TestAutomaticRoutingServesReadableAgentReplyOnAnyProvider(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, suffix, provider, wantContains, absent string
		decisions                                    []router.Decision
	}{
		{
			name: "claude_pick_drops_encrypted_payload", suffix: "f0b1", provider: providers.ProviderAnthropic,
			wantContains: "child finished: tests pass", absent: "opaque",
			decisions: []router.Decision{decision(providers.ProviderAnthropic, goldenAnthropicModel), decision(providers.ProviderOpenAI, goldenCodexModel)},
		},
		{
			name: "openai_pick_keeps_encrypted_payload", suffix: "f0b2", provider: providers.ProviderOpenAI,
			wantContains: "encrypted_content",
			decisions:    []router.Decision{decision(providers.ProviderOpenAI, goldenCodexModel), decision(providers.ProviderAnthropic, goldenAnthropicModel)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sc := goldenCodexForcedOpaqueHistoryScenario("automatic_"+tc.name,
				goldenRequest{body: goldenCodexReadableTextOpaqueHistoryTurn, headers: goldenCodexSessionHeadersFor(tc.suffix), decorateContext: goldenCodexPlanHealthyClaudeSeatCtx})
			sc.decisions = tc.decisions
			h := newGoldenHarness(t, sc)
			served := h.serve(t, sc.ingress, sc.requests[0])
			require.Equal(t, http.StatusOK, served.Response.Status, "response: %+v", served.Response.Body)
			last := served.Attempts[len(served.Attempts)-1]
			require.Equal(t, tc.provider, last.Provider, "attempts: %+v", served.Attempts)
			require.Contains(t, fmt.Sprint(last.Body), tc.wantContains)
			if tc.absent != "" {
				require.NotContains(t, fmt.Sprint(last.Body), tc.absent)
			}
		})
	}
}
