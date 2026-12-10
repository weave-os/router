package proxy

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/armid"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/escalation"
	"weave-os/router/internal/router/hmm/selection"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/rosterdata"
	"weave-os/router/internal/telemetry"
)

const (
	standInOpus          = "claude-opus-5-5"
	standInRouted        = "claude-sonnet-4-6"
	standInForced        = "claude-sonnet-4-5"
	standInHardPin       = "claude-haiku-4-5"
	standInBilling       = "x-anthropic-billing-header: cc_version=2.1.141.bb8; cc_entrypoint=cli; cc_is_subagent=true; cch=00000;"
	standInNonHMMRouting = router.Strategy("rl")
)

type standInShape int

const (
	standInMainLoop standInShape = iota
	standInMetadata
	standInBillingMarker
	standInTranscript
)

func standInBody(shape standInShape, model string) []byte {
	userID, system, prompt := "synthetic-user-session", "You are a synthetic coding agent.", "Find the synthetic parser"
	switch shape {
	case standInMainLoop:
	case standInMetadata:
		userID = "subagent:Explore"
	case standInBillingMarker:
		system = standInBilling + "\nYou are a synthetic search agent."
	case standInTranscript:
		prompt = "<transcript>\nUser: inspect the parser\n</transcript>"
	}
	return []byte(fmt.Sprintf(`{"model":%q,"max_tokens":1024,"stream":true,"metadata":{"user_id":%q},"system":[{"type":"text","text":%q}],"tools":[{"name":"Read","description":"Read a file","input_schema":{"type":"object","properties":{"path":{"type":"string"}}}}],"messages":[{"role":"user","content":%q}]}`, model, userID, system, prompt))
}

const standInStream = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"usage\":{\"input_tokens\":12,\"output_tokens\":0}}}\n\n" +
	"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
	"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"answer\"}}\n\n" +
	"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
	"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":3}}\n\n" +
	"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

type standInProvider struct {
	captureTestProvider
	decisions []router.Decision
	contexts  []context.Context
}

func (p *standInProvider) Proxy(ctx context.Context, decision router.Decision, request providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	p.body = append([]byte(nil), request.Body...)
	p.decisions = append(p.decisions, decision)
	p.contexts = append(p.contexts, ctx)
	w.Header().Set("Content-Type", "text/event-stream")
	_, err := io.WriteString(w, standInStream)
	return err
}

type standInHarness struct {
	svc             *Service
	ctx             context.Context
	upstream        *standInProvider
	router          *captureTestRouter
	classifierCalls *int
}

type standInOutcome struct {
	decision        router.Decision
	ctx             context.Context
	routerCalls     int
	classifierCalls int
}

func standInClients() (*dispatch.Clients, *standInProvider) {
	upstream := &standInProvider{}
	return dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: upstream}), upstream
}

func standInClassifierHarness(t *testing.T) standInHarness {
	t.Helper()
	classifierCalls := 0
	fixture, principal, store := classifierSessionFixture(t, func(ctx context.Context, input router.AtomicClassificationRequest) (router.ClassifierPrediction, error) {
		classifierCalls++
		return classifierMedium(ctx, input)
	})
	captureRouter := &captureTestRouter{}
	clients, upstream := standInClients()
	svc := withHMMPorts(NewService(captureRouter, clients, nil, nil, false, providers.ProviderAnthropic, standInRouted, nil))
	require.NoError(t, svc.WithClassifierSessions(fixture.classifierSessions.config, store, fixture.classifierSessions.classifier))
	classes := []string{string(escalation.Low), string(escalation.Medium), string(escalation.High), string(escalation.Maximum)}
	roster := &rosterdata.Roster{SchemaVersion: rosterdata.SchemaVersionPolicyV1, SHA256: strings.Repeat("b", 64), ClassOrder: classes, Clusters: map[string]rosterdata.Cluster{}}
	model, found := catalog.ByID(standInRouted)
	require.True(t, found)
	arm := armid.ForModel(model)
	for _, class := range classes {
		roster.Clusters[class] = rosterdata.Cluster{Arms: []string{arm}, ArmScores: map[string]float64{arm: 1}}
	}
	resolver := policy.NewResolver(map[string]struct{}{standInRouted: {}}, map[string]struct{}{providers.ProviderAnthropic: {}}, armid.ForModel, policy.ManagedProviderPolicy())
	capabilities := policy.Capabilities{SchemaVersion: policy.SchemaVersionV4, AuthoritativePerTurnSelection: true}
	routing := policy.NewSidecarRouter(policy.SidecarRouterConfig{Strategy: router.StrategyLLMClassifier, Unavailable: router.ErrClassifierUnavailable, ClassifierArtifactID: "llm-classifier-v1.0.0", ClassifierArtifactSHA256: strings.Repeat("a", 64), SelectionPolicyReleaseID: "llm-classifier-v1.0.0", SelectionPolicySHA256: roster.SHA256}, policy.AtomicClassifierFacts{Release: "llm-classifier-v1.0.0", ReleaseSHA256: strings.Repeat("a", 64)}, resolver).WithCapabilities(capabilities).WithArmSelector(selection.Selector(roster))
	svc.WithPolicyStrategy(policy.StrategySpec{Strategy: router.StrategyLLMClassifier, Router: routing, Capabilities: capabilities, Unavailable: router.ErrClassifierUnavailable})
	ctx := classifierAdmit(t, svc, principal)
	require.True(t, router.ClassifiesThreads(router.StrategyFromContext(ctx)))
	return standInHarness{svc: svc, ctx: ctx, upstream: upstream, router: captureRouter, classifierCalls: &classifierCalls}
}

func standInBaseContext(strategy router.Strategy) context.Context {
	ctx := context.WithValue(context.Background(), requestcontext.APIKeyIDContextKey{}, "synthetic-key")
	ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, uuid.NewString())
	return router.WithStrategy(ctx, strategy)
}

func standInRouter(model string) *captureTestRouter {
	return &captureTestRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: model, Reason: "hmm_policy(label=medium)", Metadata: &router.RoutingMetadata{Strategy: string(router.StrategyHMM)}}}
}

func standInHMMHarness() standInHarness {
	captureRouter := standInRouter(standInRouted)
	clients, upstream := standInClients()
	svc := withHMMPorts(NewService(captureRouter, clients, nil, newStubPinStore(), false, providers.ProviderAnthropic, standInHardPin, nil)).WithHMMRouter(captureRouter)
	return standInHarness{svc: svc, ctx: standInBaseContext(router.StrategyHMM), upstream: upstream, router: captureRouter}
}

func standInHardPinHarness(t *testing.T) standInHarness {
	t.Helper()
	captureRouter := standInRouter(standInRouted)
	clients, upstream := standInClients()
	svc := withHMMPorts(NewService(captureRouter, clients, nil, newStubPinStore(), true, providers.ProviderAnthropic, standInHardPin, nil))
	svc.WithPolicyStrategy(policy.StrategySpec{Strategy: standInNonHMMRouting, Router: captureRouter})
	require.True(t, svc.routing.HardPins().Explore)
	require.False(t, svc.strategyPorts.Ownership.Owns(standInNonHMMRouting))
	return standInHarness{svc: svc, ctx: standInBaseContext(standInNonHMMRouting), upstream: upstream, router: captureRouter}
}

func (h standInHarness) send(t *testing.T, ctx context.Context, body []byte, headers http.Header) standInOutcome {
	t.Helper()
	routerCalls, classifierCalls, served := h.router.calls, 0, len(h.upstream.decisions)
	if h.classifierCalls != nil {
		classifierCalls = *h.classifierCalls
	}
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", nil)
	for name, values := range headers {
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}
	require.NoError(t, h.svc.ProxyMessages(ctx, body, httptest.NewRecorder(), request))
	require.Len(t, h.upstream.decisions, served+1)
	out := standInOutcome{decision: h.upstream.decisions[served], ctx: h.upstream.contexts[served], routerCalls: h.router.calls - routerCalls}
	if h.classifierCalls != nil {
		out.classifierCalls = *h.classifierCalls - classifierCalls
	}
	return out
}

func standInAttr(ctx context.Context, key string) telemetry.AttrValue {
	builder := telemetry.NewAttrBuilder(2)
	applyCallerRoutingAttrs(ctx, builder)
	for _, attr := range builder.Build() {
		if attr.Key == key {
			return attr.Value
		}
	}
	return telemetry.AttrValue{}
}

func requireStandInRouted(t *testing.T, out standInOutcome) {
	t.Helper()
	require.Equal(t, standInRouted, out.decision.Model)
	require.NotEqual(t, blindExperimentPublicDecisionReason, out.decision.Reason)
	require.Positive(t, out.classifierCalls)
	require.False(t, callerModelPassthroughActive(out.ctx))
	require.False(t, standInAttr(out.ctx, "routing.caller_passthrough").GetBoolValue())
	require.NotEqual(t, string(callerRoutingSourceClientModel), standInAttr(out.ctx, "routing.caller_routing_source").GetStringValue())
	require.False(t, credentials.PickedModelOnOwnPlan(out.ctx))
}

func requireStandInPassthrough(t *testing.T, out standInOutcome, model string) {
	t.Helper()
	require.Equal(t, model, out.decision.Model)
	require.Equal(t, blindExperimentPublicDecisionReason, out.decision.Reason)
	require.Zero(t, out.routerCalls)
	require.Zero(t, out.classifierCalls)
	require.True(t, callerModelPassthroughActive(out.ctx))
}

func TestSubagentStandInPassthrough_ClaudeCodeMarkersAreRouted(t *testing.T) {
	for _, tc := range []struct {
		name  string
		shape standInShape
	}{{"a1_metadata", standInMetadata}, {"a2_billing", standInBillingMarker}} {
		t.Run(tc.name, func(t *testing.T) {
			h := standInClassifierHarness(t)
			requireStandInRouted(t, h.send(t, auth.WithClientModelPassthrough(h.ctx), standInBody(tc.shape, standInOpus), nil))
		})
	}
}

func TestSubagentStandInPassthrough_ExplicitAndNonClaudeCodeTurnsPassThrough(t *testing.T) {
	blindPassthrough := func(ctx context.Context) context.Context {
		return context.WithValue(ctx, auth.BlindExperimentContextKey{}, auth.BlindExperimentState{Active: true, Arm: auth.BlindExperimentArmPassthrough, AssignmentSource: auth.BlindExperimentAssignmentAutomatic, CanonicalSubjectKey: "synthetic-subject"})
	}
	for _, tc := range []struct {
		name    string
		shape   standInShape
		model   string
		headers http.Header
		ctx     func(context.Context) context.Context
	}{
		{name: "b_main_loop", shape: standInMainLoop, model: standInOpus},
		{name: "c_other_subagent_model", shape: standInBillingMarker, model: standInRouted},
		{name: "d1_hint_only", shape: standInMainLoop, model: standInOpus, headers: http.Header{"X-Weave-Subagent-Type": {"Explore"}}},
		{name: "d2_opencode_subagent", shape: standInMainLoop, model: standInOpus, ctx: func(ctx context.Context) context.Context {
			return requestcontext.WithClientIdentity(ctx, requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppOpencode, OpenCodeSubagent: true})
		}},
		{name: "d3_transcript_only", shape: standInTranscript, model: standInOpus},
		{name: "e1_policy_passthrough", shape: standInBillingMarker, model: standInOpus, ctx: func(ctx context.Context) context.Context {
			return auth.WithRoutingPolicy(ctx, auth.RoutingPolicy{Mode: auth.RoutingPolicyPassthrough, Revision: 1})
		}},
		{name: "e2_assigned_router_off", shape: standInBillingMarker, model: standInOpus, ctx: func(ctx context.Context) context.Context {
			return auth.WithRoutingPolicy(ctx, auth.RoutingPolicy{Mode: auth.RoutingPolicyAssigned, Revision: 1})
		}},
		{name: "e3_blind_passthrough", shape: standInBillingMarker, model: standInOpus, ctx: blindPassthrough},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := standInClassifierHarness(t)
			ctx := auth.WithClientModelPassthrough(h.ctx)
			if tc.ctx != nil {
				ctx = tc.ctx(ctx)
			}
			requireStandInPassthrough(t, h.send(t, ctx, standInBody(tc.shape, tc.model), tc.headers), tc.model)
		})
	}
}

func TestSubagentStandInPassthrough_ForceModelWins(t *testing.T) {
	h := standInHMMHarness()
	out := h.send(t, auth.WithClientModelPassthrough(h.ctx), standInBody(standInMetadata, standInOpus), http.Header{requestcontext.ForceModelHeader: {standInForced}})
	require.Equal(t, standInForced, out.decision.Model)
	require.Zero(t, out.routerCalls)
}

func TestSubagentStandInPassthrough_HardPinMatchesWeaveAuto(t *testing.T) {
	standIn := standInHardPinHarness(t)
	auto := standInHardPinHarness(t)
	standInOut := standIn.send(t, auth.WithClientModelPassthrough(standIn.ctx), standInBody(standInMetadata, standInOpus), nil)
	autoOut := auto.send(t, auto.ctx, standInBody(standInMetadata, string(router.ModelAutomatic)), nil)
	require.Equal(t, autoOut.decision.Model, standInOut.decision.Model)
	require.Equal(t, autoOut.decision.Reason, standInOut.decision.Reason)
	require.Equal(t, standInHardPin, standInOut.decision.Model)
	require.Zero(t, standInOut.routerCalls)
	require.False(t, callerModelPassthroughActive(standInOut.ctx))
}
