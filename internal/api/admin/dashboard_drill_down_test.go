package admin

import (
	"slices"
	"testing"
	"time"

	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/telemetry/turnrecord"
)

func drillDownRow(person, session, model string, at time.Time, cost float64, subscription bool) turnrecord.TelemetryDrillDownRow {
	return turnrecord.TelemetryDrillDownRow{
		TelemetryDashboardFact: turnrecord.TelemetryDashboardFact{
			DecisionModel:      model,
			DecisionType:       string(dashboardDecisionRouterPick),
			SubscriptionServed: subscription,
			RequestCount:       2,
			ActualCostUSD:      cost,
		},
		PersonID:   person,
		Linked:     person != "key",
		SessionID:  session,
		StartedAt:  at,
		FinishedAt: at.Add(time.Minute),
	}
}

func TestDrillDownMatchesClickedSeries(t *testing.T) {
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	row := drillDownRow("key", "s1", "claude-haiku-4-5", at, 1, true)
	row.TurnType = string(turntype.MainLoop)

	cases := []struct {
		name                       string
		group                      dashboardMetricGroup
		key, billing, routingState string
		models                     []string
		want                       bool
	}{
		{name: "no filter", want: true},
		{name: "model key", group: dashboardGroupModel, key: "claude-haiku-4-5", want: true},
		{name: "other model key", group: dashboardGroupModel, key: "gpt-5", want: false},
		{name: "unlinked", group: dashboardGroupUserLink, key: userLinkUnlinked, want: true},
		{name: "linked", group: dashboardGroupUserLink, key: userLinkLinked, want: false},
		{name: "same person", group: dashboardGroupPerson, key: "key", want: true},
		{name: "other person", group: dashboardGroupPerson, key: "ada", want: false},
		{name: "subscription billing", billing: billingSubscription, want: true},
		{name: "api billing", billing: billingAPI, want: false},
		{name: "passthrough only", routingState: routingStatePassthrough, want: false},
		{name: "maker models", models: []string{"gpt-5", "claude-haiku-4-5"}, want: true},
		{name: "cost type key keeps every row", group: dashboardGroupCostType, key: costTypeActual, want: true},
		{name: "turn type of this row", group: dashboardGroupTurnType, key: turnTypeWork, want: true},
		{name: "other turn type", group: dashboardGroupTurnType, key: turnTypeSubAgents, want: false},
	}
	for _, tc := range cases {
		if got := drillDownMatches(row, tc.group, tc.key, tc.models, tc.billing, tc.routingState); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDrillDownMatchesTurnTypeBuckets(t *testing.T) {
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	mainLoop := drillDownRow("key", "s1", "claude-haiku-4-5", at, 1, false)
	mainLoop.TurnType = string(turntype.MainLoop)
	unclassified := drillDownRow("key", "s2", "claude-haiku-4-5", at, 1, false)

	if !drillDownMatches(mainLoop, dashboardGroupTurnType, turnTypeWork, nil, "", "") {
		t.Error("main_loop row excluded from the work bucket")
	}
	if drillDownMatches(mainLoop, dashboardGroupTurnType, turnTypeSubAgents, nil, "", "") {
		t.Error("main_loop row matched the sub_agents bucket")
	}
	if !drillDownMatches(unclassified, dashboardGroupTurnType, turnTypeUnclassified, nil, "", "") {
		t.Error("row with no turn type excluded from the unclassified bucket")
	}
}

func TestDrillDownPeopleGroupsSessionsAndSortsByCost(t *testing.T) {
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	people := drillDownPeople([]turnrecord.TelemetryDrillDownRow{
		drillDownRow("cheap", "s1", "claude-haiku-4-5", at, 1, false),
		drillDownRow("pricey", "s2", "claude-haiku-4-5", at, 3, false),
		drillDownRow("pricey", "s2", "gpt-5", at.Add(time.Hour), 4, false),
		drillDownRow("pricey", "s3", "gpt-5", at.Add(2*time.Hour), 5, true),
	})

	if len(people) != 2 || people[0].ID != "pricey" {
		t.Fatalf("people = %+v, want pricey first", people)
	}
	if people[0].SessionCount != 2 {
		t.Fatalf("session count = %d, want 2", people[0].SessionCount)
	}
	sessions := people[0].Sessions
	if len(sessions) != 2 || sessions[0].SessionID != "s3" {
		t.Fatalf("sessions = %+v, want newest s3 first", sessions)
	}
	s2 := sessions[1]
	if len(s2.Models) != 2 || !s2.StartedAt.Equal(at) || !s2.FinishedAt.Equal(at.Add(time.Hour+time.Minute)) {
		t.Fatalf("s2 = %+v, want both model pairs spanning the session", s2)
	}
	if got := sessions[0].Models[0]; got.CatalogCostUSD != 0 || got.SubscriptionRequests != 2 {
		t.Fatalf("subscription pair = %+v, want zero billed cost and 2 subscription requests", got)
	}
}

func TestDrillDownPeopleMergesTurnTypesOfOneModel(t *testing.T) {
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	work := drillDownRow("pricey", "s1", "claude-haiku-4-5", at, 3, false)
	work.TurnType = string(turntype.MainLoop)
	work.Providers = []string{"anthropic"}
	compaction := drillDownRow("pricey", "s1", "claude-haiku-4-5", at.Add(time.Hour), 1, false)
	compaction.TurnType = string(turntype.Compaction)
	compaction.Providers = []string{"bedrock"}
	other := drillDownRow("pricey", "s1", "gpt-5", at, 2, false)

	people := drillDownPeople([]turnrecord.TelemetryDrillDownRow{work, compaction, other})

	models := people[0].Sessions[0].Models
	if len(models) != 2 {
		t.Fatalf("models = %+v, want one entry per model pair, not per turn type", models)
	}
	merged := models[0]
	if merged.DecisionModel != "claude-haiku-4-5" || merged.Requests != 4 || merged.CatalogCostUSD != 4 {
		t.Fatalf("merged = %+v, want both turn types summed into one entry", merged)
	}
	if !slices.Equal(merged.Providers, []string{"anthropic", "bedrock"}) {
		t.Fatalf("providers = %v, want the union of both turn types", merged.Providers)
	}
}
