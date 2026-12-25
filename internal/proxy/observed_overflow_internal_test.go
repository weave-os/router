package proxy

import (
	"context"
	"net/http"
	"testing"
	"time"
	"weave-os/router/internal/routingpolicy"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/telemetry/turnrecord"
	"weave-os/router/internal/translate"
)

func observedOverflowRequest() router.Request {
	return router.Request{
		GatewayProviders: map[string]struct{}{providers.ProviderAnthropicGateway: {}, providers.ProviderOpenAIGateway: {}},
		CustomBindings: map[string][]string{
			gatewayCompactionOpusModel: {providers.ProviderAnthropicGateway},
			catalog.ModelGPT6Luna:      {providers.ProviderOpenAIGateway},
		},
	}
}

// A thread GPT billed close to its cap is past Claude's 1M window even though
// the body-size estimate still fits Claude; routing there only buys a 400.
func TestExcludeObservedOverflowModelsDropsModelsPastTheThreadsUsage(t *testing.T) {
	svc, ctx, _, _ := gatewayCompactionFixture(nil)
	estimate := 900_000
	res := routingpolicy.TurnRoute{
		ContextEstimate: estimate,
		TokenizerCalibration: sessionpin.TokenizerCalibration{}.
			Observe(sessionpin.TokenizerFamilyOpenAI, 700_000, estimate, time.Now()),
	}
	req := observedOverflowRequest()
	req.Candidates.OverflowAdmittedModels = map[string]struct{}{gatewayCompactionOpusModel: {}}
	req.Candidates.ExcludedModels = map[string]struct{}{"caller-excluded": {}}

	got, _ := svc.excludeObservedOverflowModels(ctx, req, res, contextWindowOutputReserve)

	assert.Contains(t, got.Candidates.ExcludedModels, gatewayCompactionOpusModel)
	assert.Contains(t, got.Candidates.ContextWindowExcludedModels, gatewayCompactionOpusModel)
	assert.NotContains(t, got.Candidates.OverflowAdmittedModels, gatewayCompactionOpusModel)
	assert.NotContains(t, got.Candidates.ExcludedModels, catalog.ModelGPT6Luna, "700k still fits Luna")
	assert.Contains(t, got.Candidates.SafetyExcludedModels, gatewayCompactionOpusModel, "subscription bypass honors it too")
	assert.Equal(t, map[string]struct{}{"caller-excluded": {}}, req.Candidates.ExcludedModels, "the caller's exclusion set is not mutated")
}

// After compaction the body shrinks, so the same thread fits again.
func TestExcludeObservedOverflowModelsReadmitsACompactedThread(t *testing.T) {
	svc, ctx, _, _ := gatewayCompactionFixture(nil)
	res := routingpolicy.TurnRoute{
		ContextEstimate: 30_000,
		TokenizerCalibration: sessionpin.TokenizerCalibration{}.
			Observe(sessionpin.TokenizerFamilyOpenAI, 700_000, 900_000, time.Now()),
	}

	got, _ := svc.excludeObservedOverflowModels(ctx, observedOverflowRequest(), res, contextWindowOutputReserve)

	assert.Empty(t, got.Candidates.ExcludedModels)
}

func TestExcludeObservedOverflowModelsHonorsSeparateInputCap(t *testing.T) {
	const model = "gpt-6.2-sol"
	svc, ctx, _, _ := gatewayCompactionFixture(nil)
	req := observedOverflowRequest()
	req.CustomBindings[model] = []string{providers.ProviderOpenAIGateway}
	for _, prompt := range []int{922_000, 922_001} {
		res := routingpolicy.TurnRoute{
			ContextEstimate: prompt,
			TokenizerCalibration: sessionpin.TokenizerCalibration{}.
				Observe(sessionpin.TokenizerFamilyOpenAI, prompt, prompt, time.Now()),
		}
		got, _ := svc.excludeObservedOverflowModels(ctx, req, res, contextWindowOutputReserve)
		if prompt == 922_000 {
			assert.NotContains(t, got.Candidates.ExcludedModels, model)
		} else {
			assert.Contains(t, got.Candidates.ExcludedModels, model)
			assert.Contains(t, got.Candidates.SafetyExcludedModels, model)
			assert.NotContains(t, got.Candidates.ContextWindowExcludedModels, model)
		}
		assert.NotContains(t, got.Candidates.ExcludedModels, catalog.ModelGPT6Luna)
	}
}

func TestScreenPinContextWindowHonorsSeparateInputCap(t *testing.T) {
	const model = "gpt-6.2-sol"
	svc := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts()}
	ctx := context.Background()
	env, err := translate.ParseAnthropic([]byte(`{"model":"x","messages":[{"role":"user","content":"hello"}]}`))
	require.NoError(t, err)
	for _, prompt := range []int{922_000, 922_001} {
		req := router.Request{Candidates: router.Candidates{ExcludedModels: map[string]struct{}{model: {}}}}
		res := routingpolicy.TurnRoute{
			ContextEstimate: prompt,
			TokenizerCalibration: sessionpin.TokenizerCalibration{}.
				Observe(sessionpin.TokenizerFamilyOpenAI, prompt, prompt, time.Now()),
		}
		pin := turnPin{found: true, pin: sessionpin.Pin{Model: model, Provider: providers.ProviderOpenAI}}
		screenPinContextWindow(ctx, svc, env, env.RoutingFeatures(), &res, &req, &pin)
		assert.Equal(t, prompt == 922_000, pin.found)
		_, excluded := req.Candidates.ExcludedModels[model]
		assert.Equal(t, prompt > 922_000, excluded)
	}
}

func TestObservedInputAndContextOverflowKeepsCapacityDiagnosis(t *testing.T) {
	const model = "gpt-6.2-sol"
	const prompt = 1_051_000
	svc, ctx, _, _ := gatewayCompactionFixture(nil)
	req := router.Request{
		EnabledProviders: map[string]struct{}{providers.ProviderOpenAI: {}},
		CustomBindings:   map[string][]string{model: {providers.ProviderOpenAI}},
	}
	res := routingpolicy.TurnRoute{
		ContextEstimate: prompt,
		TokenizerCalibration: sessionpin.TokenizerCalibration{}.
			Observe(sessionpin.TokenizerFamilyOpenAI, prompt, prompt, time.Now()),
	}
	got, _ := svc.excludeObservedOverflowModels(ctx, req, res, contextWindowOutputReserve)
	resolver := policy.NewResolver(map[string]struct{}{model: {}}, req.EnabledProviders, func(m catalog.Model) string { return m.ID }, policy.ManagedProviderPolicy())
	resolved := resolver.Resolve(got)
	require.Empty(t, resolved.Candidates)
	require.Len(t, resolved.Diagnostics, 1)
	assert.Equal(t, policy.ExclusionContextWindow, resolved.Diagnostics[0].Reason)
	assert.False(t, candidates.JudgeForceModelPin(sessionpin.Pin{Model: model, Provider: providers.ProviderOpenAI}, got).Serve)
}

// A context overflow names its own cause in the badge instead of
// "rejected the request (client issue)".
func TestRescueDetailLineNamesContextOverflow(t *testing.T) {
	attempt := dispatch.TracedAttempt{
		Target:    inference.Target{Provider: providers.ProviderAnthropicGateway, CatalogID: gatewayCompactionOpusModel},
		Diagnosis: inference.AttemptDiagnosis{FailureOwner: string(turnrecord.FailureOwnerClient)},
		Err: &providers.UpstreamErrorResponse{
			Status: http.StatusBadRequest,
			Body:   []byte(`{"message":"prompt is too long: 1400000 tokens > 1000000 maximum"}`),
		},
	}
	line := rescueDetailLine(attempt)

	assert.Contains(t, line, "found the conversation too long for its context window")
	assert.NotContains(t, line, "rejected the request")
	assert.NotContains(t, line, "client issue")
}

// Routing skipped Claude for this thread, so an in-turn rescue must not hand
// the same turn back to it.
func TestRescueExcludedModelsHonorsObservedOverflow(t *testing.T) {
	svc, ctx, _, _ := gatewayCompactionFixture(nil)
	ctx = context.WithValue(ctx, ObservedOverflowModelsContextKey{}, []string{gatewayCompactionOpusModel})

	assert.Contains(t, svc.rescueExcludedModels(ctx), gatewayCompactionOpusModel)
}
