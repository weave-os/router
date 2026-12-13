package proxy

import (
	"context"
	"testing"
	"time"
	"weave-os/router/internal/routingpolicy"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/translate"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testSol   = "gpt-5.6-sol"
	testTerra = "gpt-6.1-terra"
	testOpus  = "claude-opus-5"
)

func ctxWithRequestSubset(ctx context.Context, models ...string) context.Context {
	return context.WithValue(ctx, requestcontext.RequestAllowedModelsContextKey{}, RequestAllowedModels{Requested: models, Effective: models, Caller: models})
}

func TestParseAllowedModelsHeader_ResolvesAliasesAndDedupes(t *testing.T) {
	got, err := ParseAllowedModelsHeader(" gpt-5-6-sol, terra ,gpt-5.6-sol,", nil, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{testSol, testTerra}, got.Requested)
	assert.Equal(t, []string{testSol, testTerra}, got.Effective)
}

func TestParseAllowedModelsHeader_UnknownAliasRejected(t *testing.T) {
	_, err := ParseAllowedModelsHeader("sol,not-a-model", nil, nil, nil)
	var headerErr *AllowedModelsHeaderError
	require.ErrorAs(t, err, &headerErr)
	assert.Contains(t, headerErr.Reason, "not-a-model")
}

func TestParseAllowedModelsHeader_BlankRejected(t *testing.T) {
	_, err := ParseAllowedModelsHeader(" , ", nil, nil, nil)
	var headerErr *AllowedModelsHeaderError
	require.ErrorAs(t, err, &headerErr)
}

func TestParseAllowedModelsHeader_IntersectsInstallationAllowlist(t *testing.T) {
	got, err := ParseAllowedModelsHeader("gpt-5-6-sol,terra", []string{testSol, testOpus}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{testSol, testTerra}, got.Requested)
	assert.Equal(t, []string{testSol}, got.Effective)
}

func TestParseAllowedModelsHeader_EmptyIntersectionFailsClosed(t *testing.T) {
	_, err := ParseAllowedModelsHeader("terra", []string{testSol}, nil, nil)
	var headerErr *AllowedModelsHeaderError
	require.ErrorAs(t, err, &headerErr)
	assert.Contains(t, headerErr.Reason, testTerra)
}

func TestParseAllowedModelsHeader_TranslatesRouteDecisionAliases(t *testing.T) {
	aliases := map[string]string{testSol: "openai-sol", testTerra: "openai-terra"}
	got, err := ParseAllowedModelsHeader("openai-sol, OPENAI-TERRA ,"+testSol, nil, aliases, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{testSol, testTerra}, got.Requested)
	assert.Equal(t, []string{testSol, testTerra}, got.Effective)
}

func TestParseAllowedModelsHeader_RouteDecisionAliasStillIntersectsAllowlist(t *testing.T) {
	aliases := map[string]string{testSol: "openai-sol", testTerra: "openai-terra"}
	got, err := ParseAllowedModelsHeader("openai-sol,openai-terra", []string{testSol}, aliases, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{testSol, testTerra}, got.Requested)
	assert.Equal(t, []string{testSol}, got.Effective)
}

func TestParseAllowedModelsHeader_UnvalidatedCatalogCollisionStillParses(t *testing.T) {
	got, err := ParseAllowedModelsHeader(testTerra, nil, map[string]string{testSol: testTerra}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{testSol}, got.Requested)
}

func TestParseAllowedModelsHeader_CatalogNamesStillResolveWithRouteDecisionAliases(t *testing.T) {
	got, err := ParseAllowedModelsHeader("terra,"+testSol, nil, map[string]string{testSol: "openai-sol"}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{testTerra, testSol}, got.Requested)
}

func TestParseAllowedModelsHeader_RouteDecisionAliasAcceptsCatalogSpellingVariants(t *testing.T) {
	got, err := ParseAllowedModelsHeader("gateway_sol:high, GATEWAY-SOL", nil, map[string]string{testSol: "Gateway.Sol"}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{testSol}, got.Requested)
}

func TestParseAllowedModelsHeader_CaseOnlyAliasCollisionNeedsExactName(t *testing.T) {
	aliases := map[string]string{testSol: "Gateway-Model", testTerra: "gateway-model"}
	got, err := ParseAllowedModelsHeader("Gateway-Model,gateway-model", nil, aliases, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{testSol, testTerra}, got.Requested)

	_, err = ParseAllowedModelsHeader("GATEWAY-MODEL", nil, aliases, nil)
	var headerErr *AllowedModelsHeaderError
	require.ErrorAs(t, err, &headerErr)
	assert.Contains(t, headerErr.Reason, "GATEWAY-MODEL")
}

func TestParseAllowedModelsHeader_UnknownNameRejectedWithRouteDecisionAliases(t *testing.T) {
	_, err := ParseAllowedModelsHeader("openai-sol,openai-unknown", nil, map[string]string{testSol: "openai-sol"}, nil)
	var headerErr *AllowedModelsHeaderError
	require.ErrorAs(t, err, &headerErr)
	assert.Contains(t, headerErr.Reason, "openai-unknown")
}

func TestAllowedModelsForRequest_SubsetNarrowsPolicyAllowlist(t *testing.T) {
	ctx := ctxWithRequestSubset(ctxWithAllowedModels("a", "b"), "b", "c")
	assert.Equal(t, map[string]struct{}{"b": {}}, allowedModelsForRequest(ctx))
	assert.Equal(t, map[string]struct{}{"a": {}, "b": {}}, installationAllowedModelSet(ctx))
}

func TestAllowedModelsForRequest_SubsetAloneRestricts(t *testing.T) {
	ctx := ctxWithRequestSubset(context.Background(), "b")
	assert.Equal(t, map[string]struct{}{"b": {}}, allowedModelsForRequest(ctx))
	assert.Nil(t, installationAllowedModelSet(ctx))
}

func TestExcludedModelsForRequest_SubsetExcludesComplementButPolicySetDoesNot(t *testing.T) {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), routing: routingpolicy.New(nil).WithAvailableModels(map[string]struct{}{"a": {}, "b": {}, "c": {}})}
	ctx := ctxWithRequestSubset(ctxWithAllowedModels("a", "b"), "b")

	got := s.excludedModelsForRequest(ctx)
	assert.NotContains(t, got, "b")
	assert.Contains(t, got, "a")
	assert.Contains(t, got, "c")

	policy := s.policyExcludedModels(ctx)
	assert.NotContains(t, policy, "a")
	assert.NotContains(t, policy, "b")
	assert.Contains(t, policy, "c")
}

func TestModelPermittedByAllowlist_IgnoresRequestSubset(t *testing.T) {
	ctx := ctxWithRequestSubset(ctxWithAllowedModels("a", "b"), "b")
	assert.True(t, modelPermittedByAllowlist(ctx, "a"))
	assert.False(t, modelPermittedByAllowlist(ctx, "c"))
}

func TestTelemetryDecisionReason_PrefixesOnlyWithSubset(t *testing.T) {
	assert.Equal(t, "cluster_argmax", telemetryDecisionReason(context.Background(), "cluster_argmax"))
	ctx := ctxWithRequestSubset(context.Background(), "b")
	assert.Equal(t, AllowlistOverrideReasonPrefix+"cluster_argmax", telemetryDecisionReason(ctx, "cluster_argmax"))
	assert.Equal(t, translate.ReasonUserForceModel, telemetryDecisionReason(ctx, translate.ReasonUserForceModel))
}

func TestRequestedAllowedModelsForTelemetry(t *testing.T) {
	assert.Nil(t, requestedAllowedModelsForTelemetry(context.Background()))
	ctx := context.WithValue(context.Background(), requestcontext.RequestAllowedModelsContextKey{}, RequestAllowedModels{
		Requested: []string{testTerra, testSol},
		Effective: []string{testSol},
	})
	assert.Equal(t, []string{testSol, testTerra}, requestedAllowedModelsForTelemetry(ctx))
}

func TestReadmitForcedModel_KeepsRequestSubsetExclusion(t *testing.T) {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), routing: routingpolicy.New(nil).WithAvailableModels(map[string]struct{}{testSol: {}, testTerra: {}, testOpus: {}})}
	ctx := ctxWithRequestSubset(context.Background(), testSol)
	env, err := translate.ParseAnthropic([]byte(`{"model":"claude-opus-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`))
	require.NoError(t, err)
	req := router.Request{Candidates: router.Candidates{ExcludedModels: s.excludedModelsForRequest(ctx)}}
	require.Contains(t, req.Candidates.ExcludedModels, testTerra)

	pin := sessionpin.Pin{Model: testTerra, Provider: providers.ProviderOpenAI}
	got := s.readmitForcedModel(ctx, req, env, translate.RoutingFeatures{MaxTokens: 16}, pin)
	assert.Contains(t, got, testTerra, "x-weave-allowed-models outranks a force")
	assert.Contains(t, got, testOpus)
}

func TestReadmitForcedModel_KeepsPolicyExclusion(t *testing.T) {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), routing: routingpolicy.New(nil).WithAvailableModels(map[string]struct{}{testSol: {}, testTerra: {}, testOpus: {}})}
	ctx := ctxWithRequestSubset(ctxWithAllowedModels(testSol, testTerra), testSol)
	env, err := translate.ParseAnthropic([]byte(`{"model":"claude-opus-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`))
	require.NoError(t, err)
	req := router.Request{Candidates: router.Candidates{ExcludedModels: s.excludedModelsForRequest(ctx)}}

	pin := sessionpin.Pin{Model: testOpus, Provider: providers.ProviderAnthropic}
	got := s.readmitForcedModel(ctx, req, env, translate.RoutingFeatures{MaxTokens: 16}, pin)
	assert.Contains(t, got, testOpus)
}

func TestReadmitForcedModel_KeepsAdvisorPairingExclusion(t *testing.T) {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), routing: routingpolicy.New(nil).WithAvailableModels(map[string]struct{}{testSol: {}, "claude-fable-5-2": {}})}
	ctx := ctxWithRequestSubset(context.Background(), testSol)
	env, err := translate.ParseAnthropic([]byte(`{"model":"claude-opus-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}],"tools":[{"type":"advisor_20260301","name":"advisor","model":"claude-opus-5"}]}`))
	require.NoError(t, err)
	req := router.Request{Candidates: router.Candidates{ExcludedModels: s.excludedModelsForRequest(ctx)}}
	require.Contains(t, req.Candidates.ExcludedModels, "claude-fable-5-2")

	pin := sessionpin.Pin{Model: "claude-fable-5-2", Provider: providers.ProviderAnthropic}
	got := s.readmitForcedModel(ctx, req, env, translate.RoutingFeatures{MaxTokens: 16}, pin)
	assert.Contains(t, got, "claude-fable-5-2", "an opus-5 advisor cannot advise fable-5.2")
}

func TestReadmitForcedModel_NoSubsetIsNoOp(t *testing.T) {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), routing: routingpolicy.New(nil).WithAvailableModels(map[string]struct{}{testSol: {}, testTerra: {}})}
	req := router.Request{Candidates: router.Candidates{ExcludedModels: map[string]struct{}{testTerra: {}}}}
	got := s.readmitForcedModel(context.Background(), req, nil, translate.RoutingFeatures{}, sessionpin.Pin{Model: testTerra})
	assert.Contains(t, got, testTerra)
}

func TestModelInRequestSubset(t *testing.T) {
	assert.True(t, modelInRequestSubset(context.Background(), testOpus))
	ctx := ctxWithRequestSubset(context.Background(), testSol)
	assert.True(t, modelInRequestSubset(ctx, testSol))
	assert.False(t, modelInRequestSubset(ctx, testOpus))
}

func TestForcedModelBinding_RefusesModelOutsideRequestSubset(t *testing.T) {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), routing: routingpolicy.New(nil).WithAvailableModels(map[string]struct{}{testSol: {}, testTerra: {}, testOpus: {}})}
	ctx := ctxWithRequestSubset(ctxWithAllowedModels(testSol, testTerra), testSol)

	binding, refusal := s.forcedModelBinding(ctx, testSol, providers.ProviderOpenAI)
	assert.Nil(t, refusal)
	assert.Equal(t, providers.ProviderOpenAI, binding)

	_, refusal = s.forcedModelBinding(ctx, testTerra, providers.ProviderOpenAI)
	assert.NotNil(t, refusal, "x-weave-allowed-models binds a forced model")

	_, refusal = s.forcedModelBinding(ctx, testOpus, providers.ProviderAnthropic)
	assert.NotNil(t, refusal, "installation allowlist still binds a forced model")
}

// A sticky pin outside the request subset must reroute inside it; a pin
// inside the subset still sticks.
func TestTurnLoop_StickyPinOutsideRequestSubsetReroutes(t *testing.T) {
	newSvc := func(fr *tierProbeRouter) *Service {
		store := &overwritingPinStore{pin: sessionpin.Pin{
			Provider:    providers.ProviderAnthropic,
			Model:       testOpus,
			Reason:      "cluster:v0.2",
			PinnedUntil: time.Now().Add(time.Hour),
		}, found: true}
		return withHMMPorts(NewService(fr, dispatch.NewClients(nil), nil, store, false,
			providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
			WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic, providers.ProviderOpenAI))
	}
	env := forceCommandEnv(t)
	feats := env.RoutingFeatures()

	fr := &tierProbeRouter{available: map[string]struct{}{testOpus: {}, "gpt-5.4-mini": {}}}
	svc := newSvc(fr)
	ctx := ctxWithRequestSubset(context.Background(), "gpt-5.4-mini")
	res, err := svc.runTurnLoop(ctx, env, feats, testTurnRequest(ctx, "key-1", uuid.New()), "", nil,
		router.Request{RequestedModel: feats.Model, Candidates: router.Candidates{ExcludedModels: svc.excludedModelsForRequest(ctx)}})

	require.NoError(t, err)
	assert.Equal(t, "gpt-5.4-mini", res.Decision.Model)
	assert.False(t, res.StickyHit)

	fr = &tierProbeRouter{available: map[string]struct{}{testOpus: {}, "gpt-5.4-mini": {}}}
	svc = newSvc(fr)
	ctx = ctxWithRequestSubset(context.Background(), testOpus, "gpt-5.4-mini")
	res, err = svc.runTurnLoop(ctx, env, feats, testTurnRequest(ctx, "key-1", uuid.New()), "", nil,
		router.Request{RequestedModel: feats.Model, Candidates: router.Candidates{ExcludedModels: svc.excludedModelsForRequest(ctx)}})

	require.NoError(t, err)
	assert.Equal(t, testOpus, res.Decision.Model)
}

func TestRequestAllowedModelsPresent(t *testing.T) {
	assert.False(t, requestAllowedModelsPresent(context.Background()))
	assert.True(t, requestAllowedModelsPresent(
		ctxWithRequestSubset(context.Background(), testSol)))
}

func TestReadmitForcedModel_GatewayBypassKeepsUnsignedHistoryGeminiExclusion(t *testing.T) {
	const gemini = "gemini-3.1-pro-preview"
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), routing: routingpolicy.New(nil).WithAvailableModels(map[string]struct{}{testOpus: {}, gemini: {}})}
	ctx := context.WithValue(gatewayKeyCtx(gemini), requestcontext.InstallationAllowedModelsContextKey{}, []string{testOpus})
	req := router.Request{Candidates: router.Candidates{ExcludedModels: s.excludedModelsForRequest(ctx)}}
	require.Contains(t, req.Candidates.ExcludedModels, gemini)
	pin := sessionpin.Pin{Model: gemini, Provider: providers.ProviderAnthropicGateway}

	fresh, err := translate.ParseAnthropic([]byte(`{"model":"x","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`))
	require.NoError(t, err)
	assert.NotContains(t, s.readmitForcedModel(ctx, req, fresh, translate.RoutingFeatures{MaxTokens: 16}, pin), gemini)

	unsigned, err := translate.ParseAnthropic([]byte(`{"model":"x","max_tokens":16,"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{}}]}]}`))
	require.NoError(t, err)
	assert.Contains(t, s.readmitForcedModel(ctx, req, unsigned, translate.RoutingFeatures{MaxTokens: 16}, pin), gemini,
		"gemini-3.x cannot take unsigned tool-call history")
}

func TestParseAllowedModelsHeader_TranslatesGatewayKeyNames(t *testing.T) {
	got, err := ParseAllowedModelsHeader("gateway-sol", nil, nil, map[string]map[string]string{providers.ProviderOpenAIGateway: {testSol: "gateway-sol"}})
	require.NoError(t, err)
	assert.Equal(t, []string{testSol}, got.Effective)
}

func TestParseAllowedModelsHeader_InstallationMapWinsAGatewayKeyName(t *testing.T) {
	cases := map[string]map[string]string{
		"same name":     {testSol: "gateway-sol"},
		"same spelling": {testSol: "Gateway.Sol"},
	}
	for name, installation := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := ParseAllowedModelsHeader("gateway-sol", nil, installation, map[string]map[string]string{providers.ProviderOpenAIGateway: {testTerra: "gateway-sol"}})
			require.NoError(t, err)
			assert.Equal(t, []string{testSol}, got.Effective)
		})
	}
}

func TestParseAllowedModelsHeader_GatewayNameSharedByTwoModelsIsUnknown(t *testing.T) {
	cases := map[string]map[string]map[string]string{
		"one key": {providers.ProviderOpenAIGateway: {testSol: "shared-name", testTerra: "shared-name"}},
		"two keys": {
			providers.ProviderOpenAIGateway:    {testSol: "shared-name"},
			providers.ProviderAnthropicGateway: {testOpus: "shared-name"},
		},
	}
	for name, gateways := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseAllowedModelsHeader("shared-name", nil, nil, gateways)
			require.Error(t, err)
		})
	}
}

func TestParseAllowedModelsHeader_GatewayNameSpellingAnotherModelKeepsThatModel(t *testing.T) {
	got, err := ParseAllowedModelsHeader(testTerra, nil, nil, map[string]map[string]string{providers.ProviderOpenAIGateway: {testSol: testTerra}})
	require.NoError(t, err)
	assert.Equal(t, []string{testTerra}, got.Effective)
}

func TestForcedModelBinding_RouteDecisionRosterKeepsGatewayBypass(t *testing.T) {
	const gemini = "gemini-3.1-pro-preview"
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), routing: routingpolicy.New(nil).WithAvailableModels(map[string]struct{}{testOpus: {}, gemini: {}})}
	ctx := flags.WithOverrides(context.WithValue(gatewayKeyCtx(gemini), requestcontext.InstallationAllowedModelsContextKey{}, []string{testOpus}),
		flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionModels: testOpus + "," + gemini}})
	routeCtx, _, err := withRouteDecisionModels(ctx, nil)
	require.NoError(t, err)

	_, refusal := s.forcedModelBinding(routeCtx, gemini, providers.ProviderAnthropicGateway)
	assert.Nil(t, refusal, "without x-weave-allowed-models a gateway force still bypasses the installation allowlist")

	callerCtx, _, err := withRouteDecisionModels(ctxWithRequestSubset(ctx, testOpus), nil)
	require.NoError(t, err)
	_, refusal = s.forcedModelBinding(callerCtx, gemini, providers.ProviderAnthropicGateway)
	assert.NotNil(t, refusal, "x-weave-allowed-models still binds a gateway force")
}

func TestTurnLoop_ForcePinOutsideRequestSubsetIsReportedDropped(t *testing.T) {
	ctx := ctxWithRequestSubset(t.Context(), "gpt-5.4-mini")
	assertTurnLoopDropsOutOfScopeForcePin(t, ctx, forcedPinDropOutsideAllowedModels)
}

func TestTurnLoop_ForcePinOutsideDelegatedScopeIsReportedDropped(t *testing.T) {
	ctx := auth.WithDelegatedSession(t.Context(), &auth.DelegatedSession{
		AllowedModels: map[string]struct{}{"gpt-5.4-mini": {}},
	})
	assertTurnLoopDropsOutOfScopeForcePin(t, ctx, "outside_delegated_model_scope")
}

func assertTurnLoopDropsOutOfScopeForcePin(t *testing.T, ctx context.Context, wantReason string) {
	t.Helper()
	store := &overwritingPinStore{pin: sessionpin.Pin{
		Provider:    providers.ProviderAnthropic,
		Model:       testOpus,
		Reason:      translate.ReasonUserForceModel,
		PinnedUntil: time.Now().Add(time.Hour),
	}, found: true}
	svc := withHMMPorts(NewService(&tierProbeRouter{available: map[string]struct{}{testOpus: {}, "gpt-5.4-mini": {}}}, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic, providers.ProviderOpenAI))
	env := forceCommandEnv(t)
	feats := env.RoutingFeatures()
	res, err := svc.runTurnLoop(ctx, env, feats, testTurnRequest(ctx, "key-1", uuid.New()), "", nil,
		router.Request{RequestedModel: feats.Model, Candidates: router.Candidates{ExcludedModels: svc.excludedModelsForRequest(ctx)}})

	require.NoError(t, err)
	assert.Equal(t, "gpt-5.4-mini", res.Decision.Model)
	assert.True(t, res.ForcedPinDropped, "the routing marker tells the user the force was not served")
	assert.Equal(t, testOpus, res.ForcedPinModel)
	assert.Equal(t, wantReason, res.ForcedPinDropReason)
}
