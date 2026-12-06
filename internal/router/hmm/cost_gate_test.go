package hmm_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/planner"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
)

var (
	stayModel  = string(catalog.ModelIDClaudeHaiku45)
	otherModel = string(catalog.ModelIDClaudeSonnet46)
)

func hmmGate() hmm.CostGate {
	return hmm.CostGate{
		RegisteredProviders: func() map[string]struct{} {
			return map[string]struct{}{providers.ProviderAnthropic: {}}
		},
	}
}

var gateNow = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func hmmPin(reason string, endedAgo time.Duration) sessionpin.Pin {
	return sessionpin.Pin{
		Provider:        providers.ProviderAnthropic,
		Model:           stayModel,
		Reason:          reason,
		LastTurnEndedAt: gateNow.Add(-endedAgo),
		PinnedUntil:     gateNow.Add(time.Hour),
	}
}

func TestHMMCostGateDecideWithoutStayPinSwitches(t *testing.T) {
	stay, plan, sticky := hmmGate().Decide(hmm.CostGateInput{
		Fresh: router.Decision{Provider: providers.ProviderAnthropic, Model: otherModel}, EstimatedInputTokens: 1000, Now: gateNow,
	})
	assert.False(t, sticky)
	assert.Empty(t, stay.Model)
	assert.Equal(t, planner.OutcomeSwitch, plan.Outcome)
	assert.Equal(t, planner.ReasonNoPin, plan.Reason)
}

func TestHMMCostGateStayPinIgnoresNonHMMActivePin(t *testing.T) {
	_, ok := hmmGate().StayPin(router.Request{}, hmmPin("cluster_scorer", time.Minute), sessionpin.Pin{}, gateNow)
	assert.False(t, ok, "active pin not written by HMM")

	got, ok := hmmGate().StayPin(router.Request{}, hmmPin("hmm_policy", time.Minute), sessionpin.Pin{}, gateNow)
	require.True(t, ok)
	assert.Equal(t, stayModel, got.Model)
}

func TestHMMCostGateStayPinPrefersMostRecentTurn(t *testing.T) {
	older := hmmPin("hmm_policy", time.Hour)
	newer := hmmPin(hmm.HistoryReason, time.Minute)
	newer.Model = otherModel
	got, ok := hmmGate().StayPin(router.Request{}, older, newer, gateNow)
	require.True(t, ok)
	assert.Equal(t, otherModel, got.Model)
}

func TestHMMCostGateNormalizeStayPinRejectsIneligibleModels(t *testing.T) {
	pin := hmmPin("hmm_policy", time.Minute)
	unavailable := hmmGate()
	unavailable.AvailableModels = map[string]struct{}{otherModel: {}}
	cases := map[string]struct {
		gate hmm.CostGate
		req  router.Request
	}{
		"excluded":             {hmmGate(), router.Request{Candidates: router.Candidates{ExcludedModels: map[string]struct{}{stayModel: {}}}}},
		"outside allowed":      {hmmGate(), router.Request{Candidates: router.Candidates{AllowedModels: map[string]struct{}{otherModel: {}}}}},
		"auto-disabled":        {hmmGate(), router.Request{Candidates: router.Candidates{AutomaticExcludedModels: map[string]struct{}{stayModel: {}}}}},
		"unavailable":          {unavailable, router.Request{}},
		"provider not enabled": {hmmGate(), router.Request{EnabledProviders: map[string]struct{}{providers.ProviderOpenAI: {}}}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, ok := tc.gate.NormalizeStayPin(tc.req, pin, gateNow)
			assert.False(t, ok)
		})
	}
	_, ok := hmmGate().NormalizeStayPin(router.Request{}, pin, gateNow)
	assert.True(t, ok, "eligible pin")
}

func TestHMMCostGateNormalizeStayPinRejectsStalePins(t *testing.T) {
	expired := hmmPin("hmm_policy", time.Minute)
	expired.PinnedUntil = gateNow.Add(-time.Second)
	noTurn := hmmPin("hmm_policy", 0)
	noTurn.LastTurnEndedAt = time.Time{}
	maxedOut := hmmPin("hmm_policy", time.Minute)
	maxedOut.LastOutputLimitAt = maxedOut.LastTurnEndedAt
	for name, pin := range map[string]sessionpin.Pin{"expired": expired, "no prior turn": noTurn, "maxed out": maxedOut} {
		t.Run(name, func(t *testing.T) {
			_, ok := hmmGate().NormalizeStayPin(router.Request{}, pin, gateNow)
			assert.False(t, ok)
		})
	}
}

func TestHMMCostGateNormalizeStayPinSplitsServedEffort(t *testing.T) {
	pin := hmmPin("hmm_policy", time.Minute)
	pin.LastServedModel = stayModel + ":high"
	got, ok := hmmGate().NormalizeStayPin(router.Request{}, pin, gateNow)
	require.True(t, ok)
	assert.Equal(t, stayModel, got.Model)
	assert.Equal(t, "high", got.Effort)
}

func TestHMMCostGateDecideSwitchesOnPricierPhaseChange(t *testing.T) {
	stay, plan, sticky := hmmGate().Decide(hmm.CostGateInput{
		ActivePin:            hmmPin("hmm_policy", time.Minute),
		Fresh:                router.Decision{Provider: providers.ProviderAnthropic, Model: otherModel, Reason: "hmm_policy:tool_execution"},
		EstimatedInputTokens: 1000,
		Now:                  gateNow,
	})
	assert.False(t, sticky)
	assert.Equal(t, stayModel, stay.Model)
	assert.Equal(t, planner.OutcomeSwitch, plan.Outcome)
	assert.Equal(t, hmm.ReasonPhaseChange, plan.Reason)
}

func TestHMMCostGateNormalizeStayPinResetsCacheOnProviderRebindAndChecksLimits(t *testing.T) {
	gate := hmm.CostGate{
		RegisteredProviders: func() map[string]struct{} {
			return map[string]struct{}{providers.ProviderDeepInfra: {}, providers.ProviderOpenRouter: {}}
		},
	}
	pin := sessionpin.Pin{
		Provider:              providers.ProviderDeepInfra,
		Model:                 catalog.ModelMiMoV26Pro,
		Reason:                "hmm_policy",
		LastTurnEndedAt:       gateNow.Add(-10 * time.Second),
		PinnedUntil:           gateNow.Add(time.Hour),
		LastCachedReadTokens:  8000,
		LastCachedWriteTokens: 2000,
		LastInputTokens:       10000,
	}

	// CustomTools is unsupported on MiMo v2.6 Pro -> reject stay pin.
	_, ok := gate.NormalizeStayPin(router.Request{
		TranslationRequirements: router.TranslationRequirements{CustomTools: true},
	}, pin, gateNow)
	assert.False(t, ok, "custom-tool unsupported model must not stay pinned")

	// DeepInfra caps MiMo v2.6 Pro at 4 images; 6 images must rebind to OpenRouter,
	// mark the rebound cache cold, and preserve LastTurnEndedAt so recency is not lost.
	imgReq := router.Request{
		HasImages:        true,
		ImageCount:       6,
		EnabledProviders: map[string]struct{}{providers.ProviderDeepInfra: {}, providers.ProviderOpenRouter: {}},
	}
	rebound, ok := gate.NormalizeStayPin(imgReq, pin, gateNow)
	require.True(t, ok)
	assert.Equal(t, providers.ProviderOpenRouter, rebound.Provider)
	assert.Zero(t, rebound.LastCachedReadTokens)
	assert.Zero(t, rebound.LastCachedWriteTokens)
	assert.Zero(t, rebound.LastInputTokens)
	assert.True(t, rebound.CacheCold)
	assert.Equal(t, pin.LastTurnEndedAt, rebound.LastTurnEndedAt)
	assert.True(t, routingpolicy.PinCacheCold(rebound, false, gateNow))
	prefix, known := routingpolicy.CacheablePrefixTokens(rebound, 10000, false)
	assert.Zero(t, prefix)
	assert.True(t, known)

	// A newer rebound active pin must still beat older HMM history in StayPin,
	// while Decide treats its rebound provider cache as cold.
	olderHistory := sessionpin.Pin{
		Provider:        providers.ProviderOpenRouter,
		Model:           catalog.ModelMiMoV26Flash,
		Reason:          hmm.HistoryReason,
		LastTurnEndedAt: gateNow.Add(-2 * time.Minute),
		PinnedUntil:     gateNow.Add(time.Hour),
	}
	chosen, ok := gate.StayPin(imgReq, pin, olderHistory, gateNow)
	require.True(t, ok)
	assert.Equal(t, catalog.ModelMiMoV26Pro, chosen.Model)
	assert.Equal(t, providers.ProviderOpenRouter, chosen.Provider)
	assert.Equal(t, pin.LastTurnEndedAt, chosen.LastTurnEndedAt)

	_, plan, _ := gate.Decide(hmm.CostGateInput{
		Request:              imgReq,
		ActivePin:            pin,
		HMMHistory:           olderHistory,
		Fresh:                router.Decision{Model: catalog.ModelMiMoV26Flash, Provider: providers.ProviderOpenRouter, Reason: "hmm_policy"},
		EstimatedInputTokens: 10000,
		Planner:              planner.EVConfig{ThresholdUSD: 0.001, ExpectedRemainingTurns: 4},
		Now:                  gateNow,
	})
	assert.True(t, plan.PinCacheCold, "rebound provider must not reuse old provider KV cache")
}
