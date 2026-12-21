package selection_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/eligibility"
	"weave-os/router/internal/router/hmm/selection"
	"weave-os/router/internal/router/rosterdata"
)

func TestRoutingDistributionUsesLivePreferenceScorer(t *testing.T) {
	roster := &rosterdata.Roster{
		SchemaVersion: rosterdata.SchemaVersionV7,
		Ranking: rosterdata.Ranking{
			Alpha:              map[string]float64{"low": 0.4},
			AlphaMin:           map[string]float64{"low": 0.05},
			AlphaMax:           map[string]float64{"low": 0.8},
			QualityBiasNeutral: 0.7,
		},
		Clusters: map[string]rosterdata.Cluster{
			"low": {
				Arms: []string{"openai/gpt-5.6-luna", "x-ai/grok-4.6"},
				ArmScores: map[string]float64{
					"openai/gpt-5.6-luna": 30,
					"x-ai/grok-4.6":       25,
				},
				ArmIndices: map[string]rosterdata.ArmIndices{
					"openai/gpt-5.6-luna": {WII: 90, WPI: 10},
					"x-ai/grok-4.6":       {WII: 55, WPI: 0},
				},
			},
		},
	}

	points, err := selection.RoutingDistribution(roster, 3, nil, nil)
	require.NoError(t, err)
	require.Len(t, points, 3)
	require.Len(t, points[0].Models, 1)
	require.Len(t, points[2].Models, 1)
	assert.NotEqual(t, points[0].Models[0].Model, points[2].Models[0].Model)
	assert.InDelta(t, 1.0, points[0].Models[0].Share, 1e-9)
	assert.Positive(t, points[0].ProjectedCostPer1KInputUSD)
	roster.SchemaVersion = rosterdata.SchemaVersionPolicyV1
	compiledPoints, err := selection.RoutingDistribution(roster, 3, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, points, compiledPoints)
}

func TestRoutingDistributionHonorsExclusions(t *testing.T) {
	roster := dynamicRoster()
	// Replace test-only IDs with catalog-backed IDs so distribution can resolve them.
	cluster := roster.Clusters["low"]
	cluster.Arms = []string{"openai/gpt-5.6-luna", "x-ai/grok-4.6"}
	cluster.ArmScores = map[string]float64{"openai/gpt-5.6-luna": 30, "x-ai/grok-4.6": 25}
	cluster.ArmIndices = map[string]rosterdata.ArmIndices{
		"openai/gpt-5.6-luna": {WII: 90, WPI: 10},
		"x-ai/grok-4.6":       {WII: 55, WPI: 0},
	}
	roster.Clusters["low"] = cluster

	points, err := selection.RoutingDistribution(
		roster,
		2,
		map[string]struct{}{"gpt-5.6-luna": {}},
		nil,
	)
	require.NoError(t, err)
	for _, point := range points {
		require.Len(t, point.Models, 1)
		assert.NotEqual(t, "gpt-5.6-luna", point.Models[0].Model)
	}
}

func TestRoutingDistributionWeightsBucketsAndHarnessMix(t *testing.T) {
	roster := &rosterdata.Roster{
		SchemaVersion: rosterdata.SchemaVersionV7,
		Ranking: rosterdata.Ranking{
			Alpha:              map[string]float64{"low": 0.4, "medium": 0.65, "high": 0.85, "maximum": 0.95},
			AlphaMin:           map[string]float64{"low": 0.05, "medium": 0.25, "high": 0.6, "maximum": 0.85},
			AlphaMax:           map[string]float64{"low": 0.8, "medium": 0.92, "high": 0.98, "maximum": 0.995},
			QualityBiasNeutral: 0.7,
		},
		Clusters: map[string]rosterdata.Cluster{
			"low": {
				Arms: []string{"openai/gpt-6-luna"},
				ArmsByHarness: map[rosterdata.Harness][]string{
					rosterdata.HarnessClaudeCode: {"anthropic/claude-haiku-5.5"},
				},
			},
			"medium": {
				Arms: []string{"openai/gpt-6.1-terra"},
				ArmsByHarness: map[rosterdata.Harness][]string{
					rosterdata.HarnessClaudeCode: {"anthropic/claude-sonnet-5.5"},
				},
			},
			"high": {
				Arms: []string{"openai/gpt-6.2-sol"},
				ArmsByHarness: map[rosterdata.Harness][]string{
					rosterdata.HarnessClaudeCode: {"anthropic/claude-opus-5.5"},
				},
			},
			"maximum": {
				Arms: []string{"openai/gpt-6.2-sol"},
				ArmsByHarness: map[rosterdata.Harness][]string{
					rosterdata.HarnessClaudeCode: {"anthropic/claude-opus-5.5"},
				},
			},
		},
	}

	points, err := selection.RoutingDistribution(roster, 2, nil, nil)
	require.NoError(t, err)
	require.Len(t, points, 2)

	shares := map[string]float64{}
	for _, share := range points[0].Models {
		shares[share.Model] = share.Share
	}
	// Production bucket weights put high+maximum near ~50% and reflect claude_code harness pins.
	assert.Greater(t, shares["gpt-6.2-sol"], 0.25)
	assert.Greater(t, shares["claude-opus-5-5"], 0.10)
	assert.Greater(t, shares["claude-sonnet-5-5"], 0.10)
	assert.Greater(t, shares["claude-haiku-5-5"], 0.08)
	assert.InDelta(t, 1.0, shares["gpt-6.2-sol"]+shares["gpt-6.1-terra"]+shares["gpt-6-luna"]+
		shares["claude-opus-5-5"]+shares["claude-sonnet-5-5"]+shares["claude-haiku-5-5"], 1e-6)
}

func TestRoutingDistributionFiltersForceModelOnlyFallbackProviderAndPlanBoundary(t *testing.T) {
	roster := &rosterdata.Roster{
		SchemaVersion: rosterdata.SchemaVersionV7,
		Clusters: map[string]rosterdata.Cluster{
			"low": {
				// qwen4-max is ForceModelOnly; deepseek-v4.1-flash is open-source with multiple providers.
				Arms: []string{"qwen/qwen4-max", "anthropic/claude-haiku-5.5", "deepseek/deepseek-v4.1-flash"},
			},
		},
	}

	// Even without exclusions, ForceModelOnly models must never be projected for automatic routing.
	points, err := selection.RoutingDistribution(roster, 2, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "claude-haiku-5-5", points[0].Models[0].Model)

	// Open-source plan boundary excludes closed-source claude-haiku-5-5, leaving deepseek-v4.1-flash.
	// Also excluding deepseek's primary provider still allows it via its fallback provider binding.
	maxPoints, err := selection.RoutingDistributionWithOptions(roster, 2, selection.DistributionOptions{
		ExcludedProviders: map[string]struct{}{"fireworks": {}},
		Boundary:          eligibility.MaxOpenSourceOnly,
	})
	require.NoError(t, err)
	require.Len(t, maxPoints[0].Models, 1)
	assert.Equal(t, "deepseek/deepseek-v4.1-flash", maxPoints[0].Models[0].Model)
}

func TestRoutingDistributionAutomaticExclusionSoftFallback(t *testing.T) {
	roster := &rosterdata.Roster{
		SchemaVersion: rosterdata.SchemaVersionV7,
		Clusters: map[string]rosterdata.Cluster{
			"low": {
				Arms: []string{"z-ai/glm-5.3-flash", "deepseek/deepseek-v4.1-flash"},
			},
			"high": {
				Arms: []string{"z-ai/glm-5.3-flash"},
			},
		},
	}

	// When any hard-eligible model remains across the roster, globally excluded models get 0% share.
	points, err := selection.RoutingDistributionWithOptions(roster, 2, selection.DistributionOptions{
		AutomaticExcludedModels: map[string]struct{}{"z-ai/glm-5.3-flash": {}},
	})
	require.NoError(t, err)
	require.Len(t, points[0].Models, 1)
	assert.Equal(t, "deepseek/deepseek-v4.1-flash", points[0].Models[0].Model)
	assert.InDelta(t, 1.0, points[0].Models[0].Share, 1e-9)

	// When every eligible model across the roster is automatically excluded, soft fallback admits it.
	fallbackPoints, err := selection.RoutingDistributionWithOptions(roster, 2, selection.DistributionOptions{
		ExcludedModels:          map[string]struct{}{"deepseek/deepseek-v4.1-flash": {}},
		AutomaticExcludedModels: map[string]struct{}{"z-ai/glm-5.3-flash": {}},
	})
	require.NoError(t, err)
	require.Len(t, fallbackPoints[0].Models, 1)
	assert.Equal(t, "z-ai/glm-5.3-flash", fallbackPoints[0].Models[0].Model)
	assert.InDelta(t, 1.0, fallbackPoints[0].Models[0].Share, 1e-9)
}

func TestRoutingDistributionEmptyAllowlistOpenRouterDenialAndMixedCustomClusters(t *testing.T) {
	roster := &rosterdata.Roster{
		SchemaVersion: rosterdata.SchemaVersionV7,
		Clusters: map[string]rosterdata.Cluster{
			"low":    {Arms: []string{"anthropic/claude-haiku-5.5"}},
			"medium": {Arms: []string{"anthropic/claude-sonnet-5.5"}},
			"high":   {Arms: []string{"anthropic/claude-opus-5.5"}},
			"custom": {Arms: []string{"openai/gpt-6-luna"}},
		},
	}

	// Non-nil empty allowlist denies every model.
	_, err := selection.RoutingDistributionWithOptions(roster, 2, selection.DistributionOptions{
		AllowedModels: map[string]struct{}{},
	})
	require.Error(t, err)

	// Excluding every non-OpenRouter provider for a model must not fall back to OpenRouter.
	openRouterOnlyRoster := &rosterdata.Roster{
		SchemaVersion: rosterdata.SchemaVersionV7,
		Clusters: map[string]rosterdata.Cluster{
			"low": {Arms: []string{"deepseek/deepseek-v4.1-flash"}},
		},
	}
	deepseekModel, ok := catalog.ByID("deepseek/deepseek-v4.1-flash")
	require.True(t, ok)
	excluded := map[string]struct{}{}
	for _, binding := range deepseekModel.Providers {
		if binding.Provider != "openrouter" {
			excluded[binding.Provider] = struct{}{}
		}
	}
	_, err = selection.RoutingDistributionWithOptions(openRouterOnlyRoster, 2, selection.DistributionOptions{
		ExcludedProviders: excluded,
	})
	require.Error(t, err)

	// Mixed standard + custom cluster scales custom cluster weight to the average covered cluster weight.
	points, err := selection.RoutingDistribution(roster, 2, nil, nil)
	require.NoError(t, err)
	shares := map[string]float64{}
	for _, share := range points[0].Models {
		shares[share.Model] = share.Share
	}
	assert.Less(t, shares["gpt-6-luna"], 0.30, "custom cluster must not dominate snapshot clusters")
	assert.Greater(t, shares["gpt-6-luna"], 0.20)
}
