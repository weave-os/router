package routingpolicy

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/sessionpin"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLogSwitchShadowRecordsTheEvictionEconomicsWithoutChangingTheServedTurn(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	var logs bytes.Buffer
	ctx := observability.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logs, nil)))
	stayPin := sessionpin.Pin{
		Model: "claude-opus-4-8", Provider: providers.ProviderAnthropic, LastServedModel: "claude-opus-4-8", LastTurnEndedAt: now.Add(-20 * time.Second),
		LastInputTokens: 1_000, LastCachedReadTokens: 399_000,
	}
	gate := continuity.CostGateInput{
		Fresh:                router.Decision{Model: "claude-sonnet-4-6"},
		EstimatedInputTokens: 401_000,
		HMMHistory: sessionpin.Pin{ModelCaches: sessionpin.ModelCaches{
			"claude-opus-4-8":   {ServedAt: now.Add(-20 * time.Second), PromptTokens: 400_000, MessageCount: 300, WriteTTLSeconds: 3600},
			"claude-sonnet-4-6": {ServedAt: now.Add(-10 * time.Minute), PromptTokens: 350_000, MessageCount: 260, WriteTTLSeconds: 300},
		}},
	}
	res := TurnRoute{
		Decision:   router.Decision{Model: "claude-sonnet-4-6"},
		cacheShape: TurnCacheShape{MessageCount: 302, UserPrompt: true},
	}

	logSwitchShadow(ctx, switchShadowTurn{StayPin: stayPin, PinPolicyGroup: "medium", Gate: gate, Now: now}, res)

	var line map[string]any
	require.NoError(t, json.Unmarshal(logs.Bytes(), &line))
	assert.Equal(t, "router.switch_shadow", line["msg"])
	assert.Equal(t, "claude-opus-4-8", line["would_serve"])
	assert.Equal(t, string(SwitchReasonDowngradePending), line["would_reason"])
	assert.Equal(t, true, line["would_diverge"])
	assert.Equal(t, true, line["downgrade"])
	assert.InDelta(t, switchDowngradeHorizonTurns, line["horizon_turns"], 0)
	assert.Greater(t, line["eviction_usd"], line["move_value_usd"])
	assert.Greater(t, line["move_value_usd"], 0.0)
	assert.Equal(t, true, line["fresh_cache_known"])
	assert.InDelta(t, 42, line["fresh_messages_since_served"], 0)
	assert.InDelta(t, 600, line["fresh_seconds_since_served"], 0)
	assert.InDelta(t, 300, line["fresh_cache_ttl_seconds"], 0)
	assert.InDelta(t, 400_000, line["prompt_tokens"], 0)
	assert.InDelta(t, 401_000, line["estimated_input_tokens"], 0)
}

func TestFreshCacheViewFallsBackToTheProviderTTLWhenNoneWasRecorded(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	view := FreshCacheView(SwitchInput{
		Fresh: "claude-sonnet-4-6", Now: now, MessageCount: 12,
		ModelCaches: sessionpin.ModelCaches{"claude-sonnet-4-6": {ServedAt: now.Add(-time.Minute), PromptTokens: 9_000, MessageCount: 10}},
	})
	assert.True(t, view.Known)
	assert.Equal(t, 2, view.MessagesSinceServed)
	assert.Equal(t, time.Minute, view.SinceServed)
	assert.Positive(t, view.TTL)
	assert.Equal(t, SwitchCacheView{}, FreshCacheView(SwitchInput{Fresh: "claude-sonnet-4-6", Now: now}))
}

func TestLogSwitchShadowPricesTheRewriteAtTheRequestedWriteTTL(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	evictionAt := func(ttl time.Duration) float64 {
		var logs bytes.Buffer
		ctx := observability.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logs, nil)))
		stayPin := sessionpin.Pin{
			Model: "claude-sonnet-4-6", Provider: providers.ProviderAnthropic, LastServedModel: "claude-sonnet-4-6", LastTurnEndedAt: now.Add(-20 * time.Second),
			LastInputTokens: 1_000, LastCachedReadTokens: 299_000,
		}
		gate := continuity.CostGateInput{Fresh: router.Decision{Model: "claude-opus-4-8"}, EstimatedInputTokens: 300_000}
		logSwitchShadow(ctx, switchShadowTurn{StayPin: stayPin, Gate: gate, Now: now}, TurnRoute{cacheShape: TurnCacheShape{MessageCount: 120, CacheWriteTTL: ttl}})
		var line map[string]any
		require.NoError(t, json.Unmarshal(logs.Bytes(), &line))
		eviction, ok := line["eviction_usd"].(float64)
		require.True(t, ok)
		return eviction
	}

	assert.Less(t, evictionAt(5*time.Minute), evictionAt(time.Hour))
}

func TestLogSwitchShadowHoldsTheUpgradeTheHMMGateWasNotConfidentIn(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	var logs bytes.Buffer
	ctx := observability.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logs, nil)))
	stayPin := sessionpin.Pin{Model: "claude-haiku-5-5", Provider: providers.ProviderAnthropic, LastServedModel: "claude-haiku-5-5", LastTurnEndedAt: now.Add(-20 * time.Second)}
	shadow := switchShadowTurn{
		StayPin: stayPin,
		Gate:    continuity.CostGateInput{Fresh: router.Decision{Model: "claude-opus-5-5"}, EstimatedInputTokens: 10_000},
		Served:  continuity.CostGateServe{UpgradeConfidence: 0.3, UpgradeConfidenceLow: true},
		Now:     now,
	}

	logSwitchShadow(ctx, shadow, TurnRoute{Decision: router.Decision{Model: "claude-haiku-5-5"}})

	var line map[string]any
	require.NoError(t, json.Unmarshal(logs.Bytes(), &line))
	assert.Equal(t, "claude-haiku-5-5", line["would_serve"])
	assert.Equal(t, string(SwitchReasonUpgradeConfidenceLow), line["would_reason"])
	assert.Equal(t, false, line["would_diverge"])
	assert.InDelta(t, 0.3, line["upgrade_confidence"], 1e-6)
	assert.Equal(t, true, line["upgrade_confidence_low"])
}

func TestLogSwitchShadowLogsTheCurrentModelDecideSwitchUsed(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	var logs bytes.Buffer
	ctx := observability.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logs, nil)))
	shadow := switchShadowTurn{
		Gate: continuity.CostGateInput{
			ActivePin: sessionpin.Pin{Model: "claude-sonnet-5-5"},
			Fresh:     router.Decision{Model: "claude-opus-5-5"}, EstimatedInputTokens: 10_000,
		},
		Now: now,
	}

	logSwitchShadow(ctx, shadow, TurnRoute{Decision: router.Decision{Model: "claude-opus-5-5"}, PriorServedModel: "claude-sonnet-5-5", PinTier: "hmm_fresh_unpinned"})

	var line map[string]any
	require.NoError(t, json.Unmarshal(logs.Bytes(), &line))
	assert.Equal(t, string(SwitchReasonFirstTurn), line["would_reason"])
	assert.Empty(t, line["current_model"])
}

func TestLogSwitchShadowMarksCacheStateFromASiblingThread(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	var logs bytes.Buffer
	ctx := observability.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logs, nil)))
	shadow := switchShadowTurn{
		StayPin: sessionpin.Pin{Model: "gpt-6-luna", Provider: providers.ProviderOpenAI, LastServedModel: "gpt-6-luna", LastTurnEndedAt: now.Add(-20 * time.Second)},
		Gate: continuity.CostGateInput{
			Fresh: router.Decision{Model: "gpt-6.1-sol"}, EstimatedInputTokens: 40_000,
			HMMHistory: sessionpin.Pin{ModelCaches: sessionpin.ModelCaches{
				"gpt-6.1-sol": {ServedAt: now.Add(-time.Minute), PromptTokens: 790_000, MessageCount: 590},
			}},
		},
		Served: continuity.CostGateServe{UpgradeConfidence: 0.9},
		Now:    now,
	}

	logSwitchShadow(ctx, shadow, TurnRoute{Decision: router.Decision{Model: "gpt-6.1-sol"}, cacheShape: TurnCacheShape{MessageCount: 40}})

	var line map[string]any
	require.NoError(t, json.Unmarshal(logs.Bytes(), &line))
	assert.Equal(t, false, line["fresh_cache_known"])
	assert.Equal(t, true, line["fresh_cache_other_thread"])
	assert.InDelta(t, 0, line["fresh_messages_since_served"], 0)
}

func TestLogSwitchShadowKeepsAPrefixCacheWarmAcrossARouterTrim(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	logLine := func(prefixBroken bool) map[string]any {
		var logs bytes.Buffer
		ctx := observability.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logs, nil)))
		shadow := switchShadowTurn{
			StayPin: sessionpin.Pin{Model: "gpt-6-luna", Provider: providers.ProviderOpenAI, LastServedModel: "gpt-6-luna", LastTurnEndedAt: now.Add(-20 * time.Second), LastInputTokens: 300_000},
			Gate: continuity.CostGateInput{
				Fresh: router.Decision{Model: "gpt-6.1-sol"}, EstimatedInputTokens: 300_000, PrefixBroken: prefixBroken,
				HMMHistory: sessionpin.Pin{ModelCaches: sessionpin.ModelCaches{
					"gpt-6-luna":  {ServedAt: now.Add(-20 * time.Second), PromptTokens: 300_000, MessageCount: 400},
					"gpt-6.1-sol": {ServedAt: now.Add(-2 * time.Minute), PromptTokens: 290_000, MessageCount: 390},
				}},
			},
			Served: continuity.CostGateServe{UpgradeConfidence: 0.9},
			Now:    now,
		}
		logSwitchShadow(ctx, shadow, TurnRoute{Decision: router.Decision{Model: "gpt-6-luna"}, cacheShape: TurnCacheShape{MessageCount: 404}})
		var line map[string]any
		require.NoError(t, json.Unmarshal(logs.Bytes(), &line))
		return line
	}

	trimmed, untrimmed := logLine(true), logLine(false)

	assert.Equal(t, true, trimmed["prefix_broken"])
	assert.Equal(t, false, trimmed["cache_cold"])
	assert.InDelta(t, untrimmed["eviction_usd"], trimmed["eviction_usd"], 1e-9)
	assert.Equal(t, untrimmed["would_reason"], trimmed["would_reason"])
}

func TestLogSwitchShadowKeepsThisThreadsCacheStateAcrossAHistoryTrim(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	var logs bytes.Buffer
	ctx := observability.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logs, nil)))
	shadow := switchShadowTurn{
		StayPin: sessionpin.Pin{Model: "gpt-6-luna", Provider: providers.ProviderOpenAI, LastServedModel: "gpt-6-luna", LastTurnEndedAt: now.Add(-20 * time.Second), LastInputTokens: 300_000},
		Gate: continuity.CostGateInput{
			Fresh: router.Decision{Model: "gpt-6.1-sol"}, EstimatedInputTokens: 200_000, PrefixBroken: true,
			HMMHistory: sessionpin.Pin{ModelCaches: sessionpin.ModelCaches{
				"gpt-6-luna":  {ServedAt: now.Add(-20 * time.Second), PromptTokens: 300_000, MessageCount: 400},
				"gpt-6.1-sol": {ServedAt: now.Add(-2 * time.Minute), PromptTokens: 290_000, MessageCount: 390},
			}},
		},
		Served: continuity.CostGateServe{UpgradeConfidence: 0.9},
		Now:    now,
	}

	logSwitchShadow(ctx, shadow, TurnRoute{Decision: router.Decision{Model: "gpt-6-luna"}, cacheShape: TurnCacheShape{MessageCount: 250}})

	var line map[string]any
	require.NoError(t, json.Unmarshal(logs.Bytes(), &line))
	assert.Equal(t, true, line["fresh_cache_known"])
	assert.Equal(t, false, line["fresh_cache_other_thread"])
	assert.Equal(t, false, line["cache_cold"])
	assert.Less(t, line["eviction_usd"], 0.5)
}

func TestLogSwitchShadowRecordsOrdinalTailProbabilities(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	var logs bytes.Buffer
	ctx := observability.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logs, nil)))
	stayPin := sessionpin.Pin{
		Model: string(catalog.ModelIDClaudeSonnet46), Provider: providers.ProviderAnthropic, PolicyGroup: "medium",
		LastServedModel: string(catalog.ModelIDClaudeSonnet46), LastTurnEndedAt: now.Add(-20 * time.Second),
	}
	gate := continuity.CostGateInput{
		Fresh: router.Decision{Model: string(catalog.ModelIDClaudeOpus48), Metadata: &router.RoutingMetadata{
			PolicyGroup:              "high",
			ClassifierPredictedLabel: "high",
			ClassifierProbabilities:  map[string]float64{"low": 0.05, "medium": 0.25, "high": 0.45, "maximum": 0.25},
		}},
		EstimatedInputTokens: 20_000,
	}
	res := TurnRoute{Decision: router.Decision{Model: string(catalog.ModelIDClaudeOpus48)}}

	logSwitchShadow(ctx, switchShadowTurn{StayPin: stayPin, PinPolicyGroup: stayPin.PolicyGroup, Gate: gate, Now: now}, res)

	var line map[string]any
	require.NoError(t, json.Unmarshal(logs.Bytes(), &line))
	assert.Equal(t, true, line["ordinal_tail_computed"])
	assert.Equal(t, "medium", line["pin_policy_group"])
	assert.Equal(t, "high", line["candidate_policy_group"])
	assert.Equal(t, "high", line["classifier_predicted_label"])
	assert.Equal(t, false, line["classifier_candidate_group_mismatch"])
	assert.InDelta(t, 0.70, line["upper_tail_prob"], 1e-12)
	assert.Equal(t, false, line["candidate_lower_tail_computed"])
	_, hasLower := line["candidate_lower_tail_prob"]
	assert.False(t, hasLower)
	assert.Equal(t, string(catalog.ModelIDClaudeOpus48), line["served_model"])
}

func TestLogSwitchShadowRecordsDowngradeLowerTailAndGroupMismatch(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	var logs bytes.Buffer
	ctx := observability.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logs, nil)))
	stayPin := sessionpin.Pin{
		Model: string(catalog.ModelIDClaudeOpus48), Provider: providers.ProviderAnthropic,
		LastServedModel: string(catalog.ModelIDClaudeOpus48), LastTurnEndedAt: now.Add(-20 * time.Second),
	}
	gate := continuity.CostGateInput{
		Fresh: router.Decision{Model: string(catalog.ModelIDClaudeSonnet46), Metadata: &router.RoutingMetadata{
			PolicyGroup:              "medium",
			ClassifierPredictedLabel: "low",
			ClassifierProbabilities:  map[string]float64{"low": 0.40, "medium": 0.35, "high": 0.20, "maximum": 0.05},
		}},
		EstimatedInputTokens: 20_000,
	}
	res := TurnRoute{Decision: router.Decision{Model: string(catalog.ModelIDClaudeSonnet46)}}

	logSwitchShadow(ctx, switchShadowTurn{StayPin: stayPin, PinPolicyGroup: "high", Gate: gate, Now: now}, res)

	var line map[string]any
	require.NoError(t, json.Unmarshal(logs.Bytes(), &line))
	assert.Equal(t, true, line["ordinal_tail_computed"])
	assert.Equal(t, "high", line["pin_policy_group"])
	assert.Equal(t, "medium", line["candidate_policy_group"])
	assert.Equal(t, "low", line["classifier_predicted_label"])
	assert.Equal(t, true, line["classifier_candidate_group_mismatch"])
	assert.InDelta(t, 0.05, line["upper_tail_prob"], 1e-12)
	assert.Equal(t, true, line["candidate_lower_tail_computed"])
	assert.InDelta(t, 0.75, line["candidate_lower_tail_prob"], 1e-12)
	assert.Equal(t, string(catalog.ModelIDClaudeSonnet46), line["served_model"])
}

func TestLogSwitchShadowMarksOrdinalTailUncomputedWhenMetadataMissing(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name           string
		stayPin        sessionpin.Pin
		pinPolicyGroup string
		fresh          router.Decision
	}{
		{
			name:           "metadata missing",
			stayPin:        sessionpin.Pin{Model: string(catalog.ModelIDClaudeSonnet46), Provider: providers.ProviderAnthropic},
			pinPolicyGroup: "medium",
			fresh:          router.Decision{Model: string(catalog.ModelIDClaudeOpus48)},
		},
		{
			name:           "policy group missing",
			stayPin:        sessionpin.Pin{Model: string(catalog.ModelIDClaudeSonnet46), Provider: providers.ProviderAnthropic},
			pinPolicyGroup: "",
			fresh: router.Decision{Model: string(catalog.ModelIDClaudeOpus48), Metadata: &router.RoutingMetadata{
				ClassifierProbabilities: map[string]float64{"low": 0.05, "medium": 0.25, "high": 0.45, "maximum": 0.25},
			}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			ctx := observability.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logs, nil)))
			gate := continuity.CostGateInput{Fresh: tc.fresh, EstimatedInputTokens: 20_000}
			res := TurnRoute{Decision: router.Decision{Model: string(catalog.ModelIDClaudeOpus48)}}

			logSwitchShadow(ctx, switchShadowTurn{StayPin: tc.stayPin, PinPolicyGroup: tc.pinPolicyGroup, Gate: gate, Now: now}, res)

			var line map[string]any
			require.NoError(t, json.Unmarshal(logs.Bytes(), &line))
			assert.Equal(t, false, line["ordinal_tail_computed"])
			for _, key := range []string{"pin_policy_group", "candidate_policy_group", "classifier_predicted_label", "classifier_candidate_group_mismatch", "upper_tail_prob", "candidate_lower_tail_computed", "candidate_lower_tail_prob"} {
				_, present := line[key]
				assert.False(t, present, "unexpected key %s", key)
			}
			assert.Equal(t, string(catalog.ModelIDClaudeOpus48), line["served_model"])
		})
	}
}
