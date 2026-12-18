package admin

import (
	"testing"
	"time"

	"weave-os/router/internal/telemetry/turnrecord"
)

func individualFact(model, decisionType string, at time.Time, requests int64, cost float64) turnrecord.TelemetryIndividualFact {
	return turnrecord.TelemetryIndividualFact{
		TelemetryDashboardFact: turnrecord.TelemetryDashboardFact{
			Bucket: at, DecisionModel: model, DecisionType: decisionType, RequestCount: requests, ActualCostUSD: cost,
		},
		PersonID: "ada",
		Linked:   true,
	}
}

func TestDashboardIndividualsSumsUsageAndRoutedModels(t *testing.T) {
	day := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	seen := day.Add(time.Hour)
	individuals := dashboardIndividuals([]turnrecord.TelemetryIndividualFact{
		individualFact("gpt-5", string(dashboardDecisionRouterPick), day, 4, 2),
		individualFact("claude-haiku-4-5", string(dashboardDecisionRouterPick), day, 3, 1),
		individualFact("gemini-2.5-pro", string(dashboardDecisionRouterPick), day.AddDate(0, 0, 1), 2, 1),
		individualFact("gpt-5-mini", string(dashboardDecisionRouterPick), day.AddDate(0, 0, 1), 1, 1),
		individualFact("claude-opus-4-1", string(dashboardDecisionPassthrough), day.AddDate(0, 0, 1), 5, 3),
	}, []turnrecord.TelemetryPerson{{ID: "ada", Linked: true, LastRequestAt: &seen}, {ID: "idle", Linked: true}})

	if len(individuals) != 2 || individuals[1].ID != "idle" || individuals[1].Requests != 0 {
		t.Fatalf("individuals = %+v, want ada plus idle with no usage", individuals)
	}
	ada := individuals[0]
	if ada.Requests != 15 || ada.CostUSD != 8 || ada.PassthroughRequests != 5 {
		t.Fatalf("ada totals = %+v", ada)
	}
	if len(ada.RequestActivity) != 2 || ada.RequestActivity[1].Value != 8 {
		t.Fatalf("request activity = %+v, want 7 then 8", ada.RequestActivity)
	}
	if len(ada.Models) != 3 || ada.Models[0].Model != "gpt-5" || ada.OtherRequests != 1 {
		t.Fatalf("models = %+v other = %d, want passthrough excluded and the fourth model in other", ada.Models, ada.OtherRequests)
	}
	if ada.LastRequestAt == nil || *ada.LastRequestAt != seen.Format(time.RFC3339) {
		t.Fatalf("last request = %v", ada.LastRequestAt)
	}
}

func TestDashboardIndividualsPromptTokens(t *testing.T) {
	claude := individualFact("claude-haiku-4-5", "router_pick", time.Time{}, 1, 0)
	claude.DecisionProvider = "anthropic"
	claude.InputTokens, claude.CacheCreationTokens, claude.CacheReadTokens = 30, 10, 60
	gpt := individualFact("gpt-5", "router_pick", time.Time{}, 1, 0)
	gpt.DecisionProvider = "openai"
	gpt.InputTokens, gpt.CacheReadTokens = 100, 60
	gemini := gpt
	gemini.DecisionModel = "gemini-2.5-pro"
	gemini.DecisionProvider = "google"
	got := dashboardIndividuals([]turnrecord.TelemetryIndividualFact{claude, gpt, gemini}, nil)[0]
	if got.PromptTokens == nil || *got.PromptTokens != 300 || got.CacheReadTokens != 180 {
		t.Fatalf("expected 180 reads across 300 prompt tokens, got %+v", got)
	}
	gateway := gpt
	gateway.DecisionProvider = "openai_gateway"
	gateway.DecisionModel = claude.DecisionModel
	mixed := dashboardIndividuals([]turnrecord.TelemetryIndividualFact{claude, gateway}, nil)[0]
	if mixed.PromptTokens == nil || *mixed.PromptTokens != 200 {
		t.Fatal("the same model can serve both fresh-only and inclusive input")
	}
	gpt.DecisionProvider = ""
	if dashboardIndividuals([]turnrecord.TelemetryIndividualFact{gpt, claude}, nil)[0].PromptTokens != nil {
		t.Fatal("unknown cache input convention should hide the share")
	}
}
