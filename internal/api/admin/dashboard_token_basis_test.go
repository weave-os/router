package admin

import (
	"math"
	"testing"
	"time"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/telemetry/turnrecord"
)

// The comparison model is priced on the tokens the serving provider reported:
// OpenAI-family input_tokens already include cache reads, Anthropic's do not.
func expectedComparison(t *testing.T, fact turnrecord.TelemetryDashboardFact, basis string) float64 {
	t.Helper()
	modelID, _ := policy.SavingsComparisonFor(router.RoutingModel(""))
	model, ok := catalog.ByID(modelID)
	if !ok || len(model.Providers) == 0 {
		t.Fatalf("comparison model %q not in catalog", modelID)
	}
	price := model.Providers[0].Price
	price.LongContext = nil
	input, creation, read := int(fact.InputTokens), int(fact.CacheCreationTokens), int(fact.CacheReadTokens)
	return catalog.EffectiveInputCost(input, creation, read, price, basis, catalog.UsageModifiers{}) +
		catalog.EffectiveOutputCost(catalog.PromptTokens(input, creation, read, basis), int(fact.OutputTokens), price, catalog.UsageModifiers{})
}

func cachedTurn(model, provider string, input int64) turnrecord.TelemetryDashboardFact {
	return turnrecord.TelemetryDashboardFact{
		DecisionModel: model, DecisionProvider: provider, DecisionType: string(dashboardDecisionRouterPick),
		RequestCount: 1, InputTokens: input, CacheReadTokens: 800_000, OutputTokens: 1_000, ActualCostUSD: 2.27,
	}
}

func TestComparisonCostReadsTokensOnTheServedProviderBasis(t *testing.T) {
	openAIServed := cachedTurn("gpt-5.6-sol", providers.ProviderOpenAI, 1_000_000)
	anthropicServed := cachedTurn("claude-sonnet-5", providers.ProviderAnthropic, 200_000)

	for name, tc := range map[string]struct {
		fact  turnrecord.TelemetryDashboardFact
		basis string
	}{
		"openai served, cache inside input": {openAIServed, providers.ProviderOpenAI},
		"anthropic served, cache separate":  {anthropicServed, providers.ProviderAnthropic},
	} {
		t.Run(name, func(t *testing.T) {
			want := expectedComparison(t, tc.fact, tc.basis)
			if got := comparisonCost(tc.fact); math.Abs(got-want) > 1e-9 {
				t.Fatalf("comparison cost = %.4f, want %.4f", got, want)
			}
		})
	}

	// Both turns sent the same 1M-token prompt (200k fresh, 800k cached), so
	// the comparison model costs the same for each.
	if a, b := comparisonCost(openAIServed), comparisonCost(anthropicServed); math.Abs(a-b) > 1e-9 {
		t.Fatalf("same prompt priced %.4f when OpenAI served it and %.4f when Anthropic did", a, b)
	}
	summary := reportSummary([]turnrecord.TelemetryDashboardFact{openAIServed})
	if want := comparisonCost(openAIServed) - openAIServed.ActualCostUSD; math.Abs(summary.SavingsUSD-want) > 1e-9 {
		t.Fatalf("savings = %.4f, want %.4f", summary.SavingsUSD, want)
	}
}

func TestDrillDownComparisonUsesTheServedProviderBasis(t *testing.T) {
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	row := func(session string, recorded bool, served ...string) turnrecord.TelemetryDrillDownRow {
		fact := cachedTurn("gpt-5.6-sol", "", 1_000_000)
		fact.Bucket = at
		return turnrecord.TelemetryDrillDownRow{
			TelemetryDashboardFact: fact, PersonID: "p", SessionID: session,
			Providers: served, ProvidersRecorded: recorded, StartedAt: at, FinishedAt: at.Add(time.Minute),
		}
	}
	people := drillDownPeople([]turnrecord.TelemetryDrillDownRow{
		row("s-"+providers.ProviderOpenRouter, true, providers.ProviderOpenAI, providers.ProviderOpenRouter),
		row("s-"+providers.ProviderAnthropic, true, providers.ProviderOpenAI, providers.ProviderAnthropic),
		row("s-unrecorded", false, providers.ProviderOpenAI),
	})
	if len(people) != 1 || len(people[0].Sessions) != 3 {
		t.Fatalf("people = %+v, want one person with three sessions", people)
	}
	byProviders := map[string]float64{}
	for _, session := range people[0].Sessions {
		byProviders[session.SessionID] = session.Models[0].ComparisonCostUSD
	}
	served := cachedTurn("gpt-5.6-sol", "", 1_000_000)
	if got, want := byProviders["s-"+providers.ProviderOpenRouter], expectedComparison(t, served, providers.ProviderOpenAI); math.Abs(got-want) > 1e-9 {
		t.Fatalf("OpenAI-family session comparison = %.4f, want %.4f", got, want)
	}
	if got, want := byProviders["s-"+providers.ProviderAnthropic], comparisonCost(served); math.Abs(got-want) > 1e-9 {
		t.Fatalf("mixed-basis session comparison = %.4f, want the unchanged %.4f", got, want)
	}
	if got, want := byProviders["s-unrecorded"], comparisonCost(served); math.Abs(got-want) > 1e-9 {
		t.Fatalf("session with unrecorded providers = %.4f, want the unchanged %.4f", got, want)
	}
}
