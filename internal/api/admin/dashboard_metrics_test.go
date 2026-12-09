package admin

import (
	"slices"
	"testing"
	"time"

	"weave-os/router/internal/router"
	"weave-os/router/internal/telemetry/turnrecord"
)

func TestFactPointsCostTypeRepricesOnlyRouterPickedAPITurns(t *testing.T) {
	bucket := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	facts := []turnrecord.TelemetryDashboardFact{
		{Bucket: bucket, DecisionModel: "claude-sonnet-5", DecisionType: string(dashboardDecisionRouterPick), RequestCount: 1, InputTokens: 1_000_000, ActualCostUSD: 1},
		{Bucket: bucket, DecisionModel: "claude-sonnet-5", DecisionType: "forced", RequestCount: 1, InputTokens: 1_000_000, ActualCostUSD: 2},
		{Bucket: bucket, DecisionModel: "claude-sonnet-5", DecisionType: string(dashboardDecisionRouterPick), SubscriptionServed: true, RequestCount: 1, InputTokens: 1_000_000, ActualCostUSD: 5},
	}

	points := factPoints(facts, dashboardMetricCost, dashboardGroupCostType, false)

	got := map[string]float64{}
	for _, point := range points {
		got[*point.Group] = point.Value
	}
	if got[costTypeActual] != 3 {
		t.Fatalf("actual cost = %v, want 3 (subscription turns cost nothing)", got[costTypeActual])
	}
	// 1M fresh input tokens at the comparison model's $4/MTok, plus the forced turn's recorded $2.
	if got[costTypeComparison] != 6 {
		t.Fatalf("comparison cost = %v, want 6", got[costTypeComparison])
	}
}

func TestFactPointsTotalCollapsesBuckets(t *testing.T) {
	first := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	facts := []turnrecord.TelemetryDashboardFact{
		{Bucket: first, DecisionModel: "a", RequestCount: 2},
		{Bucket: first.AddDate(0, 0, 1), DecisionModel: "a", RequestCount: 3},
		{Bucket: first, DecisionModel: "b", SubscriptionServed: true, RequestCount: 4},
	}

	points := factPoints(facts, dashboardMetricModelUsage, dashboardGroupBilling, true)

	if len(points) != 2 || points[0].Time != nil {
		t.Fatalf("points = %+v, want two untimed groups", points)
	}
	if *points[0].Group != billingAPI || points[0].Value != 5 || *points[1].Group != billingSubscription || points[1].Value != 4 {
		t.Fatalf("points = %+v", points)
	}
}

func TestFactsInGroupKeepsOnlyThatLabel(t *testing.T) {
	facts := []turnrecord.TelemetryDashboardFact{
		{DecisionType: string(dashboardDecisionRouterPick), ActualCostUSD: 1},
		{DecisionType: string(dashboardDecisionPassthrough), ActualCostUSD: 2},
		{DecisionType: "forced", ActualCostUSD: 4},
	}

	if got := reportSummary(factsInGroup(slices.Clone(facts), dashboardGroupRoutingState, routingStateRouted)).TotalCostUSD; got != 5 {
		t.Fatalf("routed cost = %v, want 5", got)
	}
	if got := reportSummary(factsInGroup(slices.Clone(facts), dashboardGroupRoutingState, routingStatePassthrough)).TotalCostUSD; got != 2 {
		t.Fatalf("passthrough cost = %v, want 2", got)
	}
	if got := len(factsInGroup(facts, dashboardGroupRoutingState, "")); got != 3 {
		t.Fatalf("unfiltered facts = %d, want 3", got)
	}
}

func TestListPriceSpendIgnoresLongContextTierForBucketSums(t *testing.T) {
	facts := []turnrecord.TelemetryDashboardFact{
		{DecisionModel: "claude-haiku-5-5", RequestCount: 20, InputTokens: 1_000_000},
	}

	points := factPoints(facts, dashboardMetricAPIListPriceSpend, dashboardGroupNone, true)

	// 1M fresh input tokens across 20 turns at the $0.10/MTok base rate, not the $0.50 long-context rate.
	if len(points) != 1 || points[0].Value != 0.10 {
		t.Fatalf("points = %+v, want 0.10", points)
	}
}

func TestComparisonCostPricesAutoEfficientTurnsAtItsOwnModel(t *testing.T) {
	automatic := turnrecord.TelemetryDashboardFact{DecisionModel: "claude-haiku-5-5", DecisionType: string(dashboardDecisionRouterPick), RequestCount: 1, InputTokens: 1_000_000, ActualCostUSD: 1}
	efficient := automatic
	efficient.ComparisonRoutingModel = string(router.ModelAutoEfficient)

	if got := comparisonCost(automatic); got != 4 {
		t.Fatalf("weave-auto comparison = %v, want Opus 5.5's $4 per million fresh input tokens", got)
	}
	if got := comparisonCost(efficient); got != 2 {
		t.Fatalf("weave-auto-efficient comparison = %v, want Sonnet 5.5's $2 per million fresh input tokens", got)
	}
}

func TestReportSummaryNamesTheComparisonModelItUsed(t *testing.T) {
	automatic := turnrecord.TelemetryDashboardFact{DecisionModel: "claude-haiku-5-5", DecisionType: string(dashboardDecisionRouterPick), RequestCount: 1, InputTokens: 1_000_000, ActualCostUSD: 1}
	efficient := automatic
	efficient.ComparisonRoutingModel = string(router.ModelAutoEfficient)

	if got := reportSummary([]turnrecord.TelemetryDashboardFact{automatic}).ComparisonModel; got != "Claude Opus 5.5" {
		t.Fatalf("weave-auto report comparison model = %q", got)
	}
	if got := reportSummary([]turnrecord.TelemetryDashboardFact{efficient}).ComparisonModel; got != "Claude Sonnet 5.5" {
		t.Fatalf("weave-auto-efficient report comparison model = %q", got)
	}
	if got := reportSummary(nil).ComparisonModel; got != "Claude Opus 5.5" {
		t.Fatalf("empty report comparison model = %q", got)
	}

	mixed := reportSummary([]turnrecord.TelemetryDashboardFact{automatic, efficient})
	if want := "mixed (Claude Opus 5.5 / Claude Sonnet 5.5)"; mixed.ComparisonModel != want {
		t.Fatalf("mixed report comparison model = %q, want %q", mixed.ComparisonModel, want)
	}
	want := []dashboardComparisonSavings{
		{ComparisonModel: "Claude Opus 5.5", ComparisonCostUSD: 4, SavingsUSD: 3},
		{ComparisonModel: "Claude Sonnet 5.5", ComparisonCostUSD: 2, SavingsUSD: 1},
	}
	if !slices.Equal(mixed.ComparisonModels, want) {
		t.Fatalf("mixed report breakdown = %+v, want %+v", mixed.ComparisonModels, want)
	}
	if mixed.ComparisonCostUSD != 6 || mixed.SavingsUSD != 4 {
		t.Fatalf("mixed report totals = comparison %v savings %v, want 6 and 4", mixed.ComparisonCostUSD, mixed.SavingsUSD)
	}
}

func TestReportSummaryReportsCacheTokensSeparately(t *testing.T) {
	facts := []turnrecord.TelemetryDashboardFact{
		{RequestCount: 1, InputTokens: 10, OutputTokens: 5, CacheReadTokens: 100, CacheCreationTokens: 20},
		{RequestCount: 1, InputTokens: 1, OutputTokens: 2, CacheReadTokens: 300, CacheCreationTokens: 4},
	}

	got := reportSummary(facts)

	if got.TotalTokens != 18 {
		t.Fatalf("TotalTokens = %d, want 18 (input + output only)", got.TotalTokens)
	}
	if got.CacheReadTokens != 400 || got.CacheCreationTokens != 24 {
		t.Fatalf("cache tokens = read %d, write %d; want read 400, write 24", got.CacheReadTokens, got.CacheCreationTokens)
	}
}
