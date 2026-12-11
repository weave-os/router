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

func TestHMMCostGateDecideUpgradesEqualPriceHigherTier(t *testing.T) {
	gate := hmm.CostGate{
		RegisteredProviders: func() map[string]struct{} {
			return map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenAI: {}}
		},
		UpgradeConfidenceThreshold: hmm.DefaultUpgradeConfidenceThreshold,
	}
	pin := sessionpin.Pin{
		Provider:        providers.ProviderAnthropic,
		Model:           "claude-sonnet-5-5",
		Reason:          "hmm_policy(group=medium,arm=anthropic/claude-sonnet-5.5,fallback_depth=0)",
		LastTurnEndedAt: gateNow.Add(-time.Minute),
		PinnedUntil:     gateNow.Add(time.Hour),
	}
	fresh := router.Decision{
		Provider: providers.ProviderOpenAI,
		Model:    "gpt-6.2-sol",
		Reason:   "hmm_policy(group=high,arm=openai/gpt-6.2-sol,fallback_depth=0)",
		Metadata: &router.RoutingMetadata{
			Strategy:    string(router.StrategyHMMEmbedding),
			PolicyGroup: "high",
			ChosenScore: 0.75,
		},
	}

	t.Run("confident tier upgrade switches", func(t *testing.T) {
		stay, plan, sticky := gate.Decide(hmm.CostGateInput{
			ActivePin:            pin,
			Fresh:                fresh,
			EstimatedInputTokens: 10_000,
			Now:                  gateNow,
		})
		assert.False(t, sticky)
		assert.Equal(t, "claude-sonnet-5-5", stay.Model)
		assert.Equal(t, planner.OutcomeSwitch, plan.Outcome)
		assert.Equal(t, hmm.ReasonConfidentUpgrade, plan.Reason)
	})

	t.Run("low confidence tier upgrade stays with confidence reason", func(t *testing.T) {
		lowConf := fresh
		md := *fresh.Metadata
		md.ChosenScore = 0.30
		lowConf.Metadata = &md
		stay, plan, sticky := gate.Decide(hmm.CostGateInput{
			ActivePin:            pin,
			Fresh:                lowConf,
			EstimatedInputTokens: 10_000,
			Now:                  gateNow,
		})
		assert.True(t, sticky)
		assert.Equal(t, "claude-sonnet-5-5", stay.Model)
		assert.Equal(t, planner.OutcomeStay, plan.Outcome)
		assert.Equal(t, hmm.ReasonUpgradeConfidenceLow, plan.Reason)
	})

	t.Run("phase change tier upgrade switches regardless of confidence", func(t *testing.T) {
		toolPin := pin
		toolPin.Reason = "hmm_policy:tool_execution(group=low)"
		lowConf := fresh
		md := *fresh.Metadata
		md.ChosenScore = 0.30
		lowConf.Metadata = &md
		_, plan, sticky := gate.Decide(hmm.CostGateInput{
			ActivePin:            toolPin,
			Fresh:                lowConf,
			EstimatedInputTokens: 10_000,
			Now:                  gateNow,
		})
		assert.False(t, sticky)
		assert.Equal(t, planner.OutcomeSwitch, plan.Outcome)
		assert.Equal(t, hmm.ReasonPhaseChange, plan.Reason)
	})
}

func TestHMMCostGateDecideUpgradesHigherPolicyGroupWithinSameTier(t *testing.T) {
	gate := hmm.CostGate{
		RegisteredProviders: func() map[string]struct{} {
			return map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenAI: {}}
		},
		UpgradeConfidenceThreshold: hmm.DefaultUpgradeConfidenceThreshold,
	}
	pin := sessionpin.Pin{
		Provider:        providers.ProviderAnthropic,
		Model:           "claude-sonnet-5-5",
		Reason:          "hmm_policy(group=medium)",
		PolicyGroup:     "medium",
		LastTurnEndedAt: gateNow.Add(-time.Minute),
		PinnedUntil:     gateNow.Add(time.Hour),
	}
	fresh := router.Decision{
		Provider: providers.ProviderOpenAI,
		Model:    "gpt-6.1-terra",
		Reason:   "hmm_policy(group=high)",
		Metadata: &router.RoutingMetadata{
			Strategy:    string(router.StrategyHMMEmbedding),
			PolicyGroup: "high",
			ChosenScore: 0.75,
		},
	}

	_, plan, sticky := gate.Decide(hmm.CostGateInput{
		ActivePin:            pin,
		Fresh:                fresh,
		EstimatedInputTokens: 10_000,
		Now:                  gateNow,
	})
	assert.False(t, sticky)
	assert.Equal(t, planner.OutcomeSwitch, plan.Outcome)
	assert.Equal(t, hmm.ReasonConfidentUpgrade, plan.Reason)
}

func TestHMMCostGateDecideKeepsLateralAndDowngradeSwitchesCacheGated(t *testing.T) {
	gate := hmm.CostGate{
		RegisteredProviders: func() map[string]struct{} {
			return map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenAI: {}}
		},
		UpgradeConfidenceThreshold: hmm.DefaultUpgradeConfidenceThreshold,
	}

	t.Run("equal price tier downgrade stays cache-gated", func(t *testing.T) {
		pin := sessionpin.Pin{
			Provider:        providers.ProviderOpenAI,
			Model:           "gpt-6.2-sol",
			Reason:          "hmm_policy(group=high)",
			PolicyGroup:     "high",
			LastTurnEndedAt: gateNow.Add(-time.Minute),
			PinnedUntil:     gateNow.Add(time.Hour),
		}
		fresh := router.Decision{
			Provider: providers.ProviderAnthropic,
			Model:    "claude-sonnet-5-5",
			Reason:   "hmm_policy(group=medium)",
			Metadata: &router.RoutingMetadata{
				Strategy:    string(router.StrategyHMMEmbedding),
				PolicyGroup: "medium",
				ChosenScore: 0.90,
			},
		}
		_, plan, sticky := gate.Decide(hmm.CostGateInput{
			ActivePin:            pin,
			Fresh:                fresh,
			EstimatedInputTokens: 10_000,
			Now:                  gateNow,
		})
		assert.True(t, sticky)
		assert.Equal(t, planner.OutcomeStay, plan.Outcome)
		assert.Equal(t, planner.ReasonEVNegative, plan.Reason)
	})

	t.Run("equal-price lateral same-tier switch stays cache-gated", func(t *testing.T) {
		pin := sessionpin.Pin{
			Provider:        providers.ProviderAnthropic,
			Model:           "claude-sonnet-5-5",
			Reason:          "hmm_policy(group=medium)",
			PolicyGroup:     "medium",
			LastTurnEndedAt: gateNow.Add(-time.Minute),
			PinnedUntil:     gateNow.Add(time.Hour),
		}
		fresh := router.Decision{
			Provider: providers.ProviderAnthropic,
			Model:    "claude-sonnet-5",
			Reason:   "hmm_policy(group=medium)",
			Metadata: &router.RoutingMetadata{
				Strategy:    string(router.StrategyHMMEmbedding),
				PolicyGroup: "medium",
				ChosenScore: 0.90,
			},
		}
		_, plan, sticky := gate.Decide(hmm.CostGateInput{
			ActivePin:            pin,
			Fresh:                fresh,
			EstimatedInputTokens: 10_000,
			Now:                  gateNow,
		})
		assert.True(t, sticky)
		assert.Equal(t, planner.OutcomeStay, plan.Outcome)
		assert.Equal(t, planner.ReasonEVNegative, plan.Reason)
	})

	t.Run("cheaper same-tier switch stays cache-gated", func(t *testing.T) {
		pin := sessionpin.Pin{
			Provider:        providers.ProviderAnthropic,
			Model:           "claude-sonnet-5-5",
			Reason:          "hmm_policy(group=medium)",
			PolicyGroup:     "medium",
			LastTurnEndedAt: gateNow.Add(-time.Minute),
			PinnedUntil:     gateNow.Add(time.Hour),
		}
		fresh := router.Decision{
			Provider: providers.ProviderOpenAI,
			Model:    "gpt-6.1-terra",
			Reason:   "hmm_policy(group=medium)",
			Metadata: &router.RoutingMetadata{
				Strategy:    string(router.StrategyHMMEmbedding),
				PolicyGroup: "medium",
				ChosenScore: 0.90,
			},
		}
		_, plan, sticky := gate.Decide(hmm.CostGateInput{
			ActivePin:            pin,
			Fresh:                fresh,
			EstimatedInputTokens: 10_000,
			Now:                  gateNow,
		})
		assert.True(t, sticky)
		assert.Equal(t, planner.OutcomeStay, plan.Outcome)
		assert.Equal(t, planner.ReasonEVNegative, plan.Reason)
	})
}

func TestHMMCostGateDecideKeepsSameModelWhenPolicyGroupRises(t *testing.T) {
	gate := hmm.CostGate{
		RegisteredProviders: func() map[string]struct{} {
			return map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenAI: {}}
		},
		UpgradeConfidenceThreshold: hmm.DefaultUpgradeConfidenceThreshold,
	}
	pin := sessionpin.Pin{
		Provider:        providers.ProviderAnthropic,
		Model:           "claude-sonnet-5-5",
		Reason:          "hmm_policy(group=medium)",
		PolicyGroup:     "medium",
		LastTurnEndedAt: gateNow.Add(-time.Minute),
		PinnedUntil:     gateNow.Add(time.Hour),
	}
	fresh := router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-sonnet-5-5",
		Reason:   "hmm_policy(group=high)",
		Metadata: &router.RoutingMetadata{
			Strategy:    string(router.StrategyHMMEmbedding),
			PolicyGroup: "high",
			ChosenScore: 0.90,
		},
	}
	_, plan, sticky := gate.Decide(hmm.CostGateInput{
		ActivePin:            pin,
		Fresh:                fresh,
		EstimatedInputTokens: 10_000,
		Now:                  gateNow,
	})
	assert.False(t, sticky)
	assert.Equal(t, planner.OutcomeStay, plan.Outcome)
	assert.Equal(t, planner.ReasonSameModel, plan.Reason)
}

func TestHMMCostGateServeAfterPromptGrowth(t *testing.T) {
	pin := hmmPin("hmm_policy", time.Minute)
	pin.Model = otherModel
	pin.LastCachedReadTokens = 10_000

	served := hmmGate().Serve(hmm.CostGateInput{
		ActivePin:            pin,
		Fresh:                router.Decision{Provider: providers.ProviderAnthropic, Model: stayModel},
		EstimatedInputTokens: 100_000,
		Planner:              planner.EVConfig{CorrectedEconomics: true, ExpectedRemainingTurns: 1},
		Now:                  gateNow,
	}, pin.Model)

	assert.Equal(t, stayModel, served.Decision.Model)
	assert.InDelta(t, 0.0115, served.Planner.EvictionCostUSD, 1e-9,
		"only the prior 10k-token prompt could have been cached before this turn")
}

func TestHMMCostGateNormalizeStayPinReturnsToARecoveredPlan(t *testing.T) {
	gate := hmm.CostGate{RegisteredProviders: func() map[string]struct{} {
		return map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenRouter: {}}
	}}
	pin := hmmPin("hmm_policy", time.Minute)
	pin.Provider = providers.ProviderOpenRouter
	got, ok := gate.NormalizeStayPin(router.Request{PreferredProvider: providers.ProviderOpenRouter, PlanProviders: map[string]struct{}{providers.ProviderAnthropic: {}}}, pin, gateNow)
	require.True(t, ok)
	assert.Equal(t, providers.ProviderAnthropic, got.Provider, "a usable plan outranks the preferred overflow pin")

	got, ok = gate.NormalizeStayPin(router.Request{PreferredProvider: providers.ProviderOpenRouter}, pin, gateNow)
	require.True(t, ok)
	assert.Equal(t, providers.ProviderOpenRouter, got.Provider, "without a usable plan the preferred pin stays")
}

func TestHMMCostGateOpenAIResponsesDefaultCacheRetention(t *testing.T) {
	const incumbent = "gpt-6.2-sol"
	const challenger = "gpt-6.1-terra"
	const inputTokens = 10_000
	gate := hmm.CostGate{}
	for _, tc := range []struct {
		name         string
		gap          time.Duration
		prefixBroken bool
		wantModel    string
	}{
		{name: "four minutes", gap: 4 * time.Minute, wantModel: incumbent},
		{name: "ten minutes", gap: 10 * time.Minute, wantModel: incumbent},
		{name: "thirty-one minutes", gap: 31 * time.Minute, wantModel: challenger},
		{name: "broken prefix", gap: 10 * time.Minute, prefixBroken: true, wantModel: challenger},
	} {
		t.Run(tc.name, func(t *testing.T) {
			served := gate.Serve(hmm.CostGateInput{
				Request: router.Request{EnabledProviders: map[string]struct{}{providers.ProviderOpenAI: {}}},
				ActivePin: sessionpin.Pin{
					Provider:             providers.ProviderOpenAI,
					Model:                incumbent,
					Reason:               hmm.HistoryReason,
					LastTurnEndedAt:      gateNow.Add(-tc.gap),
					PinnedUntil:          gateNow.Add(time.Hour),
					LastInputTokens:      inputTokens,
					LastCachedReadTokens: inputTokens,
				},
				Fresh:                router.Decision{Provider: providers.ProviderOpenAI, Model: challenger},
				EstimatedInputTokens: inputTokens,
				PrefixBroken:         tc.prefixBroken,
				Now:                  gateNow,
				Planner:              planner.EVConfig{CorrectedEconomics: true, ExpectedRemainingTurns: 3},
			}, incumbent)
			require.True(t, served.Planner.EvaluatedAgainstPin())
			assert.Equal(t, tc.wantModel, served.Decision.Model, "planner: %+v", served.Planner)
		})
	}
}

func TestHMMCostGateReboundPinDoesNotInheritRetainedWarmth(t *testing.T) {
	const incumbent = "gpt-6.2-sol"
	const challenger = "gpt-6.1-terra"
	const inputTokens = 10_000
	gate := hmm.CostGate{}
	// The pin was last served by Concentrate; only OpenAI is enabled now, so
	// normalization rebounds it onto the OpenAI binding. The cache written on
	// Concentrate is not reachable there, so the pin prices cold even though
	// the gap is inside OpenAI's retained-cache window.
	served := gate.Serve(hmm.CostGateInput{
		Request: router.Request{EnabledProviders: map[string]struct{}{providers.ProviderOpenAI: {}}},
		ActivePin: sessionpin.Pin{
			Provider:             providers.ProviderConcentrate,
			Model:                incumbent,
			Reason:               hmm.HistoryReason,
			LastTurnEndedAt:      gateNow.Add(-10 * time.Minute),
			PinnedUntil:          gateNow.Add(time.Hour),
			LastInputTokens:      inputTokens,
			LastCachedReadTokens: inputTokens,
		},
		Fresh:                router.Decision{Provider: providers.ProviderOpenAI, Model: challenger},
		EstimatedInputTokens: inputTokens,
		Now:                  gateNow,
		Planner:              planner.EVConfig{CorrectedEconomics: true, ExpectedRemainingTurns: 3},
	}, incumbent)
	require.True(t, served.Planner.EvaluatedAgainstPin())
	assert.True(t, served.Planner.PinCacheCold, "a rebound pin must not inherit the new provider's cache warmth: %+v", served.Planner)
	assert.Equal(t, challenger, served.Decision.Model, "planner: %+v", served.Planner)
}
