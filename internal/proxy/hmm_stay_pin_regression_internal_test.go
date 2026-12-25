package proxy

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/planner"
	"weave-os/router/internal/router/sessionpin"
)

func newHMMStayPinRegressionService() *Service {
	return withHMMPorts(NewService(
		nil,
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: nil, providers.ProviderFireworks: nil}),
		nil,
		nil,
		false,
		"anthropic", "claude-haiku-4-5",
		nil)).EditHMMConfig(func(c *hmm.Config) { c.DowngradeHysteresisTurns = 1 })
}

func hmmStayPinRegressionFresh(reason string) router.Decision {
	return router.Decision{
		Provider: providers.ProviderFireworks,
		Model:    "deepseek/deepseek-v4.1-flash",
		Reason:   reason,
		Metadata: &router.RoutingMetadata{
			Strategy:    string(router.StrategyHMM),
			RouteID:     "route-1",
			ChosenScore: 0.70,
		},
	}
}

func TestHMMCostGate_EffortQualifiedHistoryStaysOnWarmCache(t *testing.T) {
	svc := newHMMStayPinRegressionService()
	history := sessionpin.Pin{
		Provider:        providers.ProviderAnthropic,
		LastServedModel: "claude-sonnet-5:high",
		LastTurnEndedAt: time.Now().Add(-30 * time.Second),
	}

	decision, plan, sticky, stayModel := hmmCostGatedDecision(t.Context(), svc, hmm.CostGateInput{
		Request: router.Request{}, ActivePin: sessionpin.Pin{}, HMMHistory: history, Fresh: hmmStayPinRegressionFresh("hmm_policy(classifier 'fast')"),
		EstimatedInputTokens: 100, PrefixBroken: false,
	})

	assert.True(t, sticky, "an effort-qualified served identity must stay usable as the HMM stay pin")
	assert.Equal(t, "claude-sonnet-5", decision.Model)
	assert.Equal(t, "high", decision.Effort, "staying must keep the effort the session was served at")
	assert.Equal(t, "claude-sonnet-5:high", decision.ServedIdentity())
	assert.Equal(t, providers.ProviderAnthropic, decision.Provider)
	assert.Equal(t, "claude-sonnet-5", stayModel)
	assert.Equal(t, planner.OutcomeStay, plan.Outcome)
	assert.Equal(t, planner.ReasonEVNegative, plan.Reason)
}

func TestHMMCostGate_EffortQualifiedHistoryIsPricedByEVGate(t *testing.T) {
	svc := newHMMStayPinRegressionService()
	history := sessionpin.Pin{
		Provider:        providers.ProviderAnthropic,
		LastServedModel: "claude-sonnet-5:high",
		LastTurnEndedAt: time.Now().Add(-30 * time.Second),
	}

	decision, plan, sticky, stayModel := hmmCostGatedDecision(t.Context(), svc, hmm.CostGateInput{
		Request: router.Request{}, ActivePin: sessionpin.Pin{}, HMMHistory: history, Fresh: hmmStayPinRegressionFresh("hmm_policy(classifier 'fast')"),
		EstimatedInputTokens: 100_000, PrefixBroken: false,
	})

	assert.False(t, sticky)
	assert.Equal(t, "deepseek/deepseek-v4.1-flash", decision.Model)
	assert.Equal(t, "claude-sonnet-5", stayModel)
	assert.Equal(t, planner.OutcomeSwitch, plan.Outcome)
	assert.Equal(t, planner.ReasonEVPositive, plan.Reason, "the switch must come from the EV gate, not a missing pin")
}

func TestHMMCostGate_PhaseChangeStaysWhenEVDoesNotCoverWarmCache(t *testing.T) {
	svc := newHMMStayPinRegressionService()
	history := sessionpin.Pin{
		Provider:        providers.ProviderAnthropic,
		LastServedModel: "claude-sonnet-5",
		Reason:          "hmm_policy:tool_execution(label=explore)",
		LastTurnEndedAt: time.Now().Add(-30 * time.Second),
		PinnedUntil:     time.Now().Add(time.Hour),
	}

	decision, plan, sticky, stayModel := hmmCostGatedDecision(t.Context(), svc, hmm.CostGateInput{
		Request: router.Request{}, ActivePin: sessionpin.Pin{}, HMMHistory: history, Fresh: hmmStayPinRegressionFresh("hmm_policy(classifier 'balanced')"),
		EstimatedInputTokens: 100, PrefixBroken: false,
	})

	assert.True(t, sticky, "a phase change must not evict a warm cache the EV gate says is worth keeping")
	assert.Equal(t, "claude-sonnet-5", decision.Model)
	assert.Equal(t, "claude-sonnet-5", stayModel)
	assert.Equal(t, planner.OutcomeStay, plan.Outcome)
	assert.Equal(t, planner.ReasonEVNegative, plan.Reason)
	assert.True(t, plan.ShadowComputed, "phase changes must be priced by the planner")
}

func TestHMMCostGate_PhaseChangeSwitchRecordsEvictionCost(t *testing.T) {
	svc := newHMMStayPinRegressionService()
	history := sessionpin.Pin{
		Provider:        providers.ProviderAnthropic,
		LastServedModel: "claude-sonnet-5",
		Reason:          "hmm_policy:tool_execution(label=explore)",
		LastTurnEndedAt: time.Now().Add(-30 * time.Second),
		PinnedUntil:     time.Now().Add(time.Hour),
	}

	decision, plan, sticky, _ := hmmCostGatedDecision(t.Context(), svc, hmm.CostGateInput{
		Request: router.Request{}, ActivePin: sessionpin.Pin{}, HMMHistory: history, Fresh: hmmStayPinRegressionFresh("hmm_policy(classifier 'balanced')"),
		EstimatedInputTokens: 100_000, PrefixBroken: false,
	})

	assert.False(t, sticky)
	assert.Equal(t, "deepseek/deepseek-v4.1-flash", decision.Model)
	assert.Equal(t, planner.OutcomeSwitch, plan.Outcome)
	assert.Equal(t, hmm.ReasonPhaseChange, plan.Reason)
	assert.Positive(t, plan.EvictionCostUSD, "a warm-cache phase-change switch must record the eviction it pays")
}

func TestHMMCostGate_PhaseChangeUpgradeFollowsFreshAtLowConfidence(t *testing.T) {
	svc := newHMMStayPinRegressionService()
	history := sessionpin.Pin{
		Provider:        providers.ProviderAnthropic,
		LastServedModel: "claude-haiku-4-5",
		Reason:          "hmm_policy:tool_execution(label=explore)",
		LastTurnEndedAt: time.Now().Add(-30 * time.Second),
		PinnedUntil:     time.Now().Add(time.Hour),
	}
	fresh := router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-opus-4-7",
		Reason:   "hmm_policy(classifier 'high')",
		Metadata: &router.RoutingMetadata{
			Strategy:    string(router.StrategyHMM),
			RouteID:     "route-1",
			ChosenScore: 0.30,
		},
	}

	decision, plan, sticky, _ := hmmCostGatedDecision(t.Context(), svc, hmm.CostGateInput{
		Request: router.Request{}, ActivePin: sessionpin.Pin{}, HMMHistory: history, Fresh: fresh,
		EstimatedInputTokens: 10_000, PrefixBroken: false,
	})

	assert.False(t, sticky, "leaving tool execution must not trap the main loop on the cheaper explore model")
	assert.Equal(t, "claude-opus-4-7", decision.Model)
	assert.Equal(t, planner.OutcomeSwitch, plan.Outcome)
	assert.Equal(t, hmm.ReasonPhaseChange, plan.Reason)
	assert.True(t, plan.ShadowComputed, "the switch still records the planner's cost evidence")
}

func TestHMMCostGate_DefaultDowngradeConfidenceAndHysteresis(t *testing.T) {
	svc := withHMMPorts(NewService(
		nil,
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: nil}),
		nil,
		nil,
		false,
		"anthropic", "claude-haiku-4-5",
		nil))
	now := time.Now()
	warmOpus := sessionpin.Pin{
		Provider:        providers.ProviderAnthropic,
		LastServedModel: "claude-opus-4-7",
		LastTurnEndedAt: now.Add(-30 * time.Second),
	}
	lowConfidenceHaiku := router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-haiku-4-5",
		Reason:   "hmm_policy(classifier 'low' (p=0.35))",
		Metadata: &router.RoutingMetadata{
			Strategy:    string(router.StrategyHMMEmbedding),
			RouteID:     "route-low-conf",
			ChosenScore: 0.35,
		},
	}
	confidentHaiku := router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-haiku-4-5",
		Reason:   "hmm_policy(classifier 'low' (p=0.80))",
		Metadata: &router.RoutingMetadata{
			Strategy:    string(router.StrategyHMMEmbedding),
			RouteID:     "route-high-conf",
			ChosenScore: 0.80,
		},
	}

	decision, plan, sticky, _ := hmmCostGatedDecision(t.Context(), svc, hmm.CostGateInput{
		Request: router.Request{}, HMMHistory: warmOpus, Fresh: lowConfidenceHaiku,
		EstimatedInputTokens: 200_000, PrefixBroken: true,
	})
	assert.True(t, sticky, "low-confidence downgrade must stay on strong incumbent even when cache is cold")
	assert.Equal(t, "claude-opus-4-7", decision.Model)
	assert.Equal(t, planner.OutcomeStay, plan.Outcome)
	assert.Equal(t, hmm.ReasonDowngradeConfidenceLow, plan.Reason)

	decision, plan, sticky, _ = hmmCostGatedDecision(t.Context(), svc, hmm.CostGateInput{
		Request: router.Request{}, HMMHistory: warmOpus, Fresh: confidentHaiku,
		EstimatedInputTokens: 200_000, PrefixBroken: true,
	})
	assert.True(t, sticky, "first confident downgrade vote must be held by default 2-turn hysteresis")
	assert.Equal(t, "claude-opus-4-7", decision.Model)
	assert.Equal(t, planner.OutcomeStay, plan.Outcome)
	assert.Equal(t, hmm.ReasonDowngradeHysteresis, plan.Reason)

	secondVotePin := warmOpus
	secondVotePin.ConsecutiveDowngradeVotes = 1
	decision, plan, sticky, _ = hmmCostGatedDecision(t.Context(), svc, hmm.CostGateInput{
		Request: router.Request{}, HMMHistory: secondVotePin, Fresh: confidentHaiku,
		EstimatedInputTokens: 200_000, PrefixBroken: true,
	})
	assert.False(t, sticky, "second consecutive confident downgrade vote clears hysteresis when EV is positive")
	assert.Equal(t, "claude-haiku-4-5", decision.Model)
	assert.Equal(t, planner.OutcomeSwitch, plan.Outcome)
	assert.Equal(t, planner.ReasonEVPositive, plan.Reason)
}
