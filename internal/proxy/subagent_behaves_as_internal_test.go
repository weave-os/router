package proxy

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"
)

// The installer's Weave Auto picker entry declares behavesAs=claude-opus-5-5
// and always sends X-Weave-Model-Passthrough: 1. Claude Code subagents send
// the behavesAs model literally, so those turns must be routed, not served
// as a caller-selected pick. Main-loop picks still pass through.
const (
	subagentBehavesAsOpus           = "claude-opus-5-5"
	subagentBehavesAsRouted         = "claude-sonnet-4-6"
	subagentBehavesAsHardPin        = "claude-haiku-4-5"
	subagentBehavesAsForced         = "claude-sonnet-4-5"
	subagentBehavesAsBillingHeader  = "x-anthropic-billing-header: cc_version=2.1.141.bb8; cc_entrypoint=cli; cc_is_subagent=true; cch=00000;"
	subagentBehavesAsNonHMMStrategy = router.Strategy("rl")
	subagentBehavesAsMetadata       = "user_synthetic_account__session_00000000-0000-4000-8000-000000000001"
)

type subagentBehavesAsShape int

const (
	subagentBehavesAsMainLoop subagentBehavesAsShape = iota
	subagentBehavesAsBillingMarker
	subagentBehavesAsMetadataMarker
)

func subagentBehavesAsBody(shape subagentBehavesAsShape, model string) string {
	userID, system := subagentBehavesAsMetadata, "You are a synthetic coding agent."
	switch shape {
	case subagentBehavesAsMainLoop:
	case subagentBehavesAsBillingMarker:
		system = subagentBehavesAsBillingHeader + "\nYou are a synthetic search agent."
	case subagentBehavesAsMetadataMarker:
		userID = "subagent:Explore"
	}
	return fmt.Sprintf(`{"model":%q,"max_tokens":1024,"stream":true,"metadata":{"user_id":%q},`+
		`"system":[{"type":"text","text":%q}],`+
		`"tools":[{"name":"Read","description":"Read a file","input_schema":{"type":"object","properties":{"path":{"type":"string"}}}}],`+
		`"messages":[{"role":"user","content":"Find the synthetic parser"}]}`, model, userID, system)
}

type subagentBehavesAsPinStore struct {
	*stubPinStore
	pins map[string]sessionpin.Pin
}

func (s *subagentBehavesAsPinStore) Get(ctx context.Context, key [sessionpin.SessionKeyLen]byte, role string) (sessionpin.Pin, bool, error) {
	if _, _, err := s.stubPinStore.Get(ctx, key, role); err != nil {
		return sessionpin.Pin{}, false, err
	}
	pin, found := s.pins[role]
	return pin, found, nil
}

const subagentBehavesAsStream = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"usage\":{\"input_tokens\":12,\"output_tokens\":0}}}\n\n" +
	"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
	"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"answer\"}}\n\n" +
	"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
	"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":3}}\n\n" +
	"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

type subagentBehavesAsProvider struct {
	captureTestProvider
	served []router.Decision
}

func (p *subagentBehavesAsProvider) Proxy(_ context.Context, decision router.Decision, request providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	p.body = append([]byte(nil), request.Body...)
	p.served = append(p.served, decision)
	w.Header().Set("Content-Type", "text/event-stream")
	_, err := io.WriteString(w, subagentBehavesAsStream)
	return err
}

type subagentBehavesAsHarness struct {
	upstream        *subagentBehavesAsProvider
	svc             *Service
	ctx             context.Context
	routedModel     string
	router          *captureTestRouter
	classifierCalls *int
}

type subagentBehavesAsOutcome struct {
	model, reason, body string
	routerCalls         int
	classifierCalls     int
}

func (o subagentBehavesAsOutcome) passedThrough(model string) bool {
	return o.model == model && o.reason == blindExperimentPublicDecisionReason && o.routerCalls == 0 && o.classifierCalls == 0
}

func (h subagentBehavesAsHarness) send(t *testing.T, ctx context.Context, body string) subagentBehavesAsOutcome {
	t.Helper()
	routerCalls, classifierCallsBefore, servedBefore := h.router.calls, 0, len(h.upstream.served)
	if h.classifierCalls != nil {
		classifierCallsBefore = *h.classifierCalls
	}
	recorder := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", nil)
	require.NoError(t, h.svc.ProxyMessages(ctx, []byte(body), recorder, httpReq))
	out := subagentBehavesAsOutcome{
		model:       recorder.Header().Get(requestcontext.HeaderRouterModel),
		reason:      recorder.Header().Get(requestcontext.HeaderRouterDecision),
		body:        recorder.Body.String(),
		routerCalls: h.router.calls - routerCalls,
	}
	require.Len(t, h.upstream.served, servedBefore+1, "turn must reach the dispatch boundary once")
	out.model = h.upstream.served[servedBefore].Model
	if h.classifierCalls != nil {
		out.classifierCalls = *h.classifierCalls - classifierCallsBefore
	}
	return out
}

func subagentBehavesAsBaseContext(installationID string) context.Context {
	ctx := context.WithValue(context.Background(), requestcontext.APIKeyIDContextKey{}, "synthetic-key")
	ctx = requestcontext.WithClientIdentity(ctx, requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppClaudeCode})
	return context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, installationID)
}

func subagentBehavesAsRouter() *captureTestRouter {
	return &captureTestRouter{decision: router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    subagentBehavesAsRouted,
		Reason:   "hmm_policy(label=medium)",
		Metadata: &router.RoutingMetadata{Strategy: string(router.StrategyHMM)},
	}}
}

func subagentBehavesAsClients() (*dispatch.Clients, *subagentBehavesAsProvider) {
	upstream := &subagentBehavesAsProvider{}
	return dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: upstream}), upstream
}

func subagentBehavesAsHMM(t *testing.T, store sessionpin.Store) subagentBehavesAsHarness {
	t.Helper()
	captureRouter := subagentBehavesAsRouter()
	clients, upstream := subagentBehavesAsClients()
	svc := withHMMPorts(NewService(captureRouter, clients, nil, store, false, providers.ProviderAnthropic, subagentBehavesAsHardPin, nil)).WithHMMRouter(captureRouter)
	return subagentBehavesAsHarness{upstream: upstream, svc: svc, ctx: router.WithStrategy(subagentBehavesAsBaseContext(uuid.NewString()), router.StrategyHMM), routedModel: subagentBehavesAsRouted, router: captureRouter}
}

func subagentBehavesAsExploreHardPin(t *testing.T, store sessionpin.Store) subagentBehavesAsHarness {
	t.Helper()
	captureRouter := subagentBehavesAsRouter()
	clients, upstream := subagentBehavesAsClients()
	svc := withHMMPorts(NewService(captureRouter, clients, nil, store, true, providers.ProviderAnthropic, subagentBehavesAsHardPin, nil))
	require.True(t, svc.routing.HardPins().Explore)
	svc.WithPolicyStrategy(policy.StrategySpec{Strategy: subagentBehavesAsNonHMMStrategy, Router: captureRouter})
	require.False(t, svc.strategyPorts.Ownership.Owns(subagentBehavesAsNonHMMStrategy))
	return subagentBehavesAsHarness{upstream: upstream, svc: svc, ctx: router.WithStrategy(subagentBehavesAsBaseContext(uuid.NewString()), subagentBehavesAsNonHMMStrategy), routedModel: subagentBehavesAsHardPin, router: captureRouter}
}

func subagentBehavesAsClassifier(t *testing.T, _ sessionpin.Store) subagentBehavesAsHarness {
	t.Helper()
	classifierCalls := 0
	fixture, principal, classifierStore := classifierSessionFixture(t, func(ctx context.Context, input router.AtomicClassificationRequest) (router.ClassifierPrediction, error) {
		classifierCalls++
		return classifierMedium(ctx, input)
	})
	captureRouter := &captureTestRouter{}
	clients, upstream := subagentBehavesAsClients()
	svc := withHMMPorts(NewService(captureRouter, clients, nil, nil, false, providers.ProviderAnthropic, subagentBehavesAsRouted, nil))
	require.NoError(t, svc.WithClassifierSessions(fixture.classifierSessions.config, classifierStore, fixture.classifierSessions.classifier))
	classes := []string{string(escalation.Low), string(escalation.Medium), string(escalation.High), string(escalation.Maximum)}
	roster := &rosterdata.Roster{SchemaVersion: rosterdata.SchemaVersionPolicyV1, SHA256: strings.Repeat("b", 64), ClassOrder: classes, Clusters: map[string]rosterdata.Cluster{}}
	model, found := catalog.ByID(subagentBehavesAsRouted)
	require.True(t, found)
	arm := armid.ForModel(model)
	for _, class := range classes {
		roster.Clusters[class] = rosterdata.Cluster{Arms: []string{arm}, ArmScores: map[string]float64{arm: 1}}
	}
	resolver := policy.NewResolver(map[string]struct{}{subagentBehavesAsRouted: {}}, map[string]struct{}{providers.ProviderAnthropic: {}}, armid.ForModel, policy.ManagedProviderPolicy())
	capabilities := policy.Capabilities{SchemaVersion: policy.SchemaVersionV4, AuthoritativePerTurnSelection: true}
	routing := policy.NewSidecarRouter(policy.SidecarRouterConfig{Strategy: router.StrategyLLMClassifier, Unavailable: router.ErrClassifierUnavailable, ClassifierArtifactID: "llm-classifier-v1.0.0", ClassifierArtifactSHA256: strings.Repeat("a", 64), SelectionPolicyReleaseID: "llm-classifier-v1.0.0", SelectionPolicySHA256: roster.SHA256}, policy.AtomicClassifierFacts{Release: "llm-classifier-v1.0.0", ReleaseSHA256: strings.Repeat("a", 64)}, resolver).WithCapabilities(capabilities).WithArmSelector(selection.Selector(roster))
	svc.WithPolicyStrategy(policy.StrategySpec{Strategy: router.StrategyLLMClassifier, Router: routing, Capabilities: capabilities, Unavailable: router.ErrClassifierUnavailable})
	ctx := classifierAdmit(t, svc, requestcontext.WithClientIdentity(principal, requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppClaudeCode}))
	require.True(t, router.ClassifiesThreads(router.StrategyFromContext(ctx)))
	return subagentBehavesAsHarness{upstream: upstream, svc: svc, ctx: ctx, routedModel: subagentBehavesAsRouted, router: captureRouter, classifierCalls: &classifierCalls}
}

var subagentBehavesAsStrategies = []struct {
	name  string
	build func(*testing.T, sessionpin.Store) subagentBehavesAsHarness
}{
	{"classifier", subagentBehavesAsClassifier},
	{"hmm", subagentBehavesAsHMM},
	{"explore_hard_pin", subagentBehavesAsExploreHardPin},
}

func (h subagentBehavesAsHarness) requireRouted(t *testing.T, out subagentBehavesAsOutcome) {
	t.Helper()
	require.NotEqual(t, blindExperimentPublicDecisionReason, out.reason, "subagent behavesAs turn must not be a caller-model passthrough")
	require.Equal(t, h.routedModel, out.model, "subagent behavesAs turn must be served by automatic routing")
	if h.classifierCalls != nil {
		require.Positive(t, out.classifierCalls, "classifier input must be built for the subagent turn")
	}
	require.NotContains(t, out.body, pickedModelNoticeAdvice, "a routed subagent must not claim the model was picked")
}

func TestSubagentBehavesAs_RoutesUnderEveryStrategy(t *testing.T) {
	for _, strategy := range subagentBehavesAsStrategies {
		for _, shape := range []struct {
			name  string
			shape subagentBehavesAsShape
		}{{"billing_marker", subagentBehavesAsBillingMarker}, {"metadata_marker", subagentBehavesAsMetadataMarker}} {
			t.Run(strategy.name+"/"+shape.name, func(t *testing.T) {
				h := strategy.build(t, newStubPinStore())
				out := h.send(t, auth.WithClientModelPassthrough(h.ctx), subagentBehavesAsBody(shape.shape, subagentBehavesAsOpus))
				h.requireRouted(t, out)
			})
		}
	}
}

func TestSubagentBehavesAs_CanonicalVariantsRoute(t *testing.T) {
	variants := []string{
		"claude-opus-5-5[1m]",
		"Claude-Opus-5-5",
		" claude-opus-5-5 ",
		"claude-opus-5.5",
		"claude-opus-5-5:high",
	}
	for _, strategy := range subagentBehavesAsStrategies {
		for _, variant := range variants {
			t.Run(strategy.name+"/"+variant, func(t *testing.T) {
				h := strategy.build(t, newStubPinStore())
				out := h.send(t, auth.WithClientModelPassthrough(h.ctx), subagentBehavesAsBody(subagentBehavesAsBillingMarker, variant))
				h.requireRouted(t, out)
			})
		}
	}
}

func TestSubagentBehavesAs_CanonicalBehavesAsCandidate(t *testing.T) {
	for model, want := range map[string]string{
		"claude-opus-5-5:high": "claude-opus-5-5",
		"claude-opus-5.5":      "claude-opus-5-5",
		"Claude-Opus-5-5":      "claude-opus-5-5",
		"claude-opus-5-5[1m]":  "claude-opus-5-5",
		" claude-opus-5-5 ":    "claude-opus-5-5",
	} {
		require.Equal(t, want, canonicalBehavesAsCandidate(model), model)
	}
	require.NotEqual(t, "claude-opus-5-5", canonicalBehavesAsCandidate("claude-sonnet-4-5"))
}

func TestSubagentBehavesAs_MainLoopPickPassesThrough(t *testing.T) {
	for _, strategy := range subagentBehavesAsStrategies {
		t.Run(strategy.name, func(t *testing.T) {
			h := strategy.build(t, newStubPinStore())
			out := h.send(t, auth.WithClientModelPassthrough(h.ctx), subagentBehavesAsBody(subagentBehavesAsMainLoop, subagentBehavesAsOpus))
			require.True(t, out.passedThrough(subagentBehavesAsOpus), "explicit main-loop Opus pick must pass through: %+v", out)
			require.Contains(t, out.body, pickedModelNoticeAdvice, "main-loop pick keeps the picked-model notice")
		})
	}
}

// Accepted deviation: an Opus pick with no stored force pin still sees that
// session's Opus subagent turns routed.
func TestSubagentBehavesAs_SameSessionOnlySubagentRouted(t *testing.T) {
	for _, strategy := range subagentBehavesAsStrategies {
		t.Run(strategy.name, func(t *testing.T) {
			h := strategy.build(t, newStubPinStore())
			ctx := auth.WithClientModelPassthrough(h.ctx)
			main := h.send(t, ctx, subagentBehavesAsBody(subagentBehavesAsMainLoop, subagentBehavesAsOpus))
			require.True(t, main.passedThrough(subagentBehavesAsOpus), "main loop: %+v", main)
			h.requireRouted(t, h.send(t, ctx, subagentBehavesAsBody(subagentBehavesAsBillingMarker, subagentBehavesAsOpus)))
			mainAfterSubagent := h.send(t, ctx, subagentBehavesAsBody(subagentBehavesAsMainLoop, subagentBehavesAsOpus))
			require.True(t, mainAfterSubagent.passedThrough(subagentBehavesAsOpus), "main loop after subagent: %+v", mainAfterSubagent)
		})
	}
}

func subagentBehavesAsForcedPin(role string) sessionpin.Pin {
	return sessionpin.Pin{
		Role:        role,
		Provider:    providers.ProviderAnthropic,
		Model:       subagentBehavesAsForced,
		Reason:      translate.ReasonUserForceModel,
		PinnedUntil: time.Now().Add(time.Hour),
	}
}

func TestSubagentBehavesAs_ForceModelPinServed(t *testing.T) {
	for _, strategy := range subagentBehavesAsStrategies[1:] {
		t.Run(strategy.name, func(t *testing.T) {
			store := &subagentBehavesAsPinStore{stubPinStore: newStubPinStore(), pins: map[string]sessionpin.Pin{
				routingpolicy.ForceModelSessionRole: subagentBehavesAsForcedPin(routingpolicy.ForceModelSessionRole),
			}}
			h := strategy.build(t, store)
			out := h.send(t, auth.WithClientModelPassthrough(h.ctx), subagentBehavesAsBody(subagentBehavesAsBillingMarker, subagentBehavesAsOpus))
			require.Equal(t, subagentBehavesAsForced, out.model, "force-model pin must serve the subagent: %+v", out)
			require.Equal(t, translate.ReasonUserForceModel, out.reason)
		})
	}
}

func TestSubagentBehavesAs_LegacyUserForcedSessionPinServed(t *testing.T) {
	pins := map[string]sessionpin.Pin{}
	for _, role := range []string{sessionpin.DefaultRole, roleForTier(catalog.TierLow), roleForTier(catalog.TierMid), roleForTier(catalog.TierHigh)} {
		pins[role] = subagentBehavesAsForcedPin(role)
	}
	for _, strategy := range subagentBehavesAsStrategies[1:] {
		t.Run(strategy.name, func(t *testing.T) {
			h := strategy.build(t, &subagentBehavesAsPinStore{stubPinStore: newStubPinStore(), pins: pins})
			out := h.send(t, auth.WithClientModelPassthrough(h.ctx), subagentBehavesAsBody(subagentBehavesAsBillingMarker, subagentBehavesAsOpus))
			require.Equal(t, subagentBehavesAsForced, out.model, "legacy user-forced pin must serve the subagent: %+v", out)
			require.True(t, routingpolicy.IsUserForcedReason(out.reason), "reason %q", out.reason)
		})
	}
}

// The classifier strategy is excluded: today an unservable pick there cannot
// fall back because classifier input was never built under passthrough.
func TestSubagentBehavesAs_UnservableOpusFallsBackToRouting(t *testing.T) {
	for _, strategy := range subagentBehavesAsStrategies[1:] {
		t.Run(strategy.name, func(t *testing.T) {
			h := strategy.build(t, newStubPinStore())
			ctx := context.WithValue(auth.WithClientModelPassthrough(h.ctx), requestcontext.InstallationExcludedModelsContextKey{}, []string{subagentBehavesAsOpus})
			h.requireRouted(t, h.send(t, ctx, subagentBehavesAsBody(subagentBehavesAsBillingMarker, subagentBehavesAsOpus)))
			main := h.send(t, ctx, subagentBehavesAsBody(subagentBehavesAsMainLoop, subagentBehavesAsOpus))
			require.NotEqual(t, subagentBehavesAsOpus, main.model, "unservable main-loop pick keeps routing: %+v", main)
			require.NotEqual(t, blindExperimentPublicDecisionReason, main.reason)
		})
	}
}

func TestSubagentBehavesAs_PolicyAndExperimentPassthroughUnchanged(t *testing.T) {
	withBlindExperimentPassthrough := func(ctx context.Context) context.Context {
		return context.WithValue(ctx, auth.BlindExperimentContextKey{}, auth.BlindExperimentState{
			Active: true, Arm: auth.BlindExperimentArmPassthrough,
			AssignmentSource: auth.BlindExperimentAssignmentAutomatic, CanonicalSubjectKey: "synthetic-subject",
		})
	}
	for _, tc := range []struct {
		name string
		ctx  func(context.Context) context.Context
	}{
		{"policy_passthrough", func(ctx context.Context) context.Context {
			return auth.WithRoutingPolicy(ctx, auth.RoutingPolicy{Mode: auth.RoutingPolicyPassthrough, Revision: 1})
		}},
		{"policy_passthrough_with_client_header", func(ctx context.Context) context.Context {
			return auth.WithClientModelPassthrough(auth.WithRoutingPolicy(ctx, auth.RoutingPolicy{Mode: auth.RoutingPolicyPassthrough, Revision: 1}))
		}},
		{"policy_assigned", func(ctx context.Context) context.Context {
			return auth.WithRoutingPolicy(ctx, auth.RoutingPolicy{Mode: auth.RoutingPolicyAssigned, Revision: 1})
		}},
		{"policy_assigned_with_client_header", func(ctx context.Context) context.Context {
			return auth.WithClientModelPassthrough(auth.WithRoutingPolicy(ctx, auth.RoutingPolicy{Mode: auth.RoutingPolicyAssigned, Revision: 1}))
		}},
		{"blind_experiment_passthrough", withBlindExperimentPassthrough},
		{"blind_experiment_passthrough_with_client_header", func(ctx context.Context) context.Context {
			return auth.WithClientModelPassthrough(withBlindExperimentPassthrough(ctx))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := subagentBehavesAsHMM(t, newStubPinStore())
			out := h.send(t, tc.ctx(h.ctx), subagentBehavesAsBody(subagentBehavesAsBillingMarker, subagentBehavesAsOpus))
			require.Equal(t, subagentBehavesAsOpus, out.model, "%+v", out)
			require.Zero(t, out.routerCalls, "%+v", out)
		})
	}
}

func TestSubagentBehavesAs_OtherSubagentModelsPassThrough(t *testing.T) {
	for _, strategy := range subagentBehavesAsStrategies {
		for _, model := range []string{"claude-haiku-4-5", "claude-sonnet-4-5"} {
			t.Run(strategy.name+"/"+model, func(t *testing.T) {
				h := strategy.build(t, newStubPinStore())
				out := h.send(t, auth.WithClientModelPassthrough(h.ctx), subagentBehavesAsBody(subagentBehavesAsBillingMarker, model))
				require.True(t, out.passedThrough(model), "subagent asking for %s must pass through: %+v", model, out)
			})
		}
	}
}

func TestSubagentBehavesAs_RoutedSubagentHasNoPickedModelNotice(t *testing.T) {
	for _, strategy := range subagentBehavesAsStrategies {
		t.Run(strategy.name, func(t *testing.T) {
			h := strategy.build(t, newStubPinStore())
			out := h.send(t, auth.WithClientModelPassthrough(h.ctx), subagentBehavesAsBody(subagentBehavesAsBillingMarker, subagentBehavesAsOpus))
			require.NotContains(t, out.body, pickedModelNoticeAdvice)
			require.NotContains(t, out.body, "not routing")
			require.NotEqual(t, blindExperimentPublicDecisionReason, out.reason, "notice suppression must come from routing the turn: %+v", out)
		})
	}
}

func TestSubagentBehavesAs_UnidentifiedClientPassesThrough(t *testing.T) {
	h := subagentBehavesAsHMM(t, newStubPinStore())
	ctx := requestcontext.WithClientIdentity(auth.WithClientModelPassthrough(h.ctx), requestcontext.ClientIdentity{})
	out := h.send(t, ctx, subagentBehavesAsBody(subagentBehavesAsBillingMarker, subagentBehavesAsOpus))
	require.True(t, out.passedThrough(subagentBehavesAsOpus), "%+v", out)
}

func TestSubagentBehavesAs_RoutedTurnKeepsOwnPlanFunding(t *testing.T) {
	received := auth.WithClientModelPassthrough(subagentBehavesAsBaseContext(uuid.NewString()))
	rerouted := context.WithValue(auth.WithoutClientModelPassthrough(received), credentials.AnthropicSubscriptionContextKey{}, "synthetic-subscription")
	routed := routingpolicy.TurnRoute{TurnType: turntype.SubAgentDispatch, Decision: router.Decision{Provider: providers.ProviderAnthropic, Model: subagentBehavesAsRouted}}
	funded := withPickedModelFunding(rerouted, false, providers.ProviderAnthropic)
	require.True(t, credentials.PickedModelOnOwnPlan(withSubagentBehavesAsFunding(funded, rerouted, received, routed)))

	notRerouted := context.WithValue(received, credentials.AnthropicSubscriptionContextKey{}, "synthetic-subscription")
	pinServed := routed
	pinServed.CallerModelPassthrough = false
	funded = withPickedModelFunding(notRerouted, false, providers.ProviderAnthropic)
	require.False(t, credentials.PickedModelOnOwnPlan(withSubagentBehavesAsFunding(funded, notRerouted, received, pinServed)),
		"a turn whose passthrough admission did not drop must not be funded as a reroute")

	unflagged := subagentBehavesAsBaseContext(uuid.NewString())
	require.False(t, credentials.PickedModelOnOwnPlan(withSubagentBehavesAsFunding(unflagged, unflagged, unflagged, routed)))
}
