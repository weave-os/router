package admin

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"weave-os/router/internal/telemetry/turnrecord"
)

func TestDashboardIndividualsCarriesPipelineLabelAsUnlinked(t *testing.T) {
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	fact := individualFact("gpt-5", string(dashboardDecisionRouterPick), at, 2, 1)
	fact.PersonID, fact.Linked, fact.AttributionLabel = "key-1", false, "Build pipeline"
	person := individualFact("gpt-5", string(dashboardDecisionRouterPick), at, 1, 1)

	individuals := dashboardIndividuals([]turnrecord.TelemetryIndividualFact{fact, person}, nil)

	byID := map[string]dashboardIndividual{}
	for _, individual := range individuals {
		byID[individual.ID] = individual
	}
	if got := byID["key-1"]; got.Linked || got.AttributionLabel != "Build pipeline" {
		t.Fatalf("pipeline individual = %+v, want unlinked with its label", got)
	}
	if got := byID["ada"]; !got.Linked || got.AttributionLabel != "" {
		t.Fatalf("person individual = %+v, want linked without a label", got)
	}
	raw, err := json.Marshal(byID["ada"])
	if err != nil || strings.Contains(string(raw), "attribution_label") {
		t.Fatalf("person JSON = %s (%v), want no attribution_label", raw, err)
	}
	raw, err = json.Marshal(byID["key-1"])
	if err != nil || !strings.Contains(string(raw), `"attribution_label":"Build pipeline"`) {
		t.Fatalf("pipeline JSON = %s (%v), want attribution_label", raw, err)
	}
}

func TestDrillDownPeopleCarriesPipelineLabelAsUnlinked(t *testing.T) {
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	row := drillDownRow("key-1", "s1", "gpt-5", at, 1, false)
	row.Linked, row.AttributionLabel = false, "QA pipeline"

	people := drillDownPeople([]turnrecord.TelemetryDrillDownRow{row})

	if len(people) != 1 || people[0].Linked || people[0].AttributionLabel != "QA pipeline" {
		t.Fatalf("people = %+v, want one unlinked entry with its label", people)
	}
	raw, err := json.Marshal(people[0])
	if err != nil || !strings.Contains(string(raw), `"attribution_label":"QA pipeline"`) {
		t.Fatalf("JSON = %s (%v), want attribution_label", raw, err)
	}
}
