package admin

import (
	"cmp"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"

	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/telemetry/turnrecord"
)

const individualTopModels = 3

type dashboardActivityPoint struct {
	Time  int64   `json:"time"`
	Value float64 `json:"value"`
}

type dashboardIndividualModel struct {
	Model    string `json:"model"`
	Requests int64  `json:"requests"`
}

type dashboardIndividual struct {
	ID                  string                     `json:"id"`
	Linked              bool                       `json:"linked"`
	DisplayName         string                     `json:"display_name"`
	Email               string                     `json:"email"`
	LastRequestAt       *string                    `json:"last_request_at"`
	Requests            int64                      `json:"requests"`
	CostUSD             float64                    `json:"cost_usd"`
	PromptTokens        *int64                     `json:"prompt_tokens"`
	InputTokens         int64                      `json:"input_tokens"`
	OutputTokens        int64                      `json:"output_tokens"`
	CacheReadTokens     int64                      `json:"cache_read_tokens"`
	CacheCreationTokens int64                      `json:"cache_creation_tokens"`
	PassthroughRequests int64                      `json:"passthrough_requests"`
	RequestActivity     []dashboardActivityPoint   `json:"request_activity"`
	CostActivity        []dashboardActivityPoint   `json:"cost_activity"`
	PassthroughActivity []dashboardActivityPoint   `json:"passthrough_activity"`
	Models              []dashboardIndividualModel `json:"models"`
	OtherRequests       int64                      `json:"other_requests"`
}

type dashboardIndividualsResponse struct {
	Individuals []dashboardIndividual `json:"individuals"`
}

func MetricsIndividualsHandler(queries turnrecord.Queries) gin.HandlerFunc {
	return func(c *gin.Context) {
		granularity := c.DefaultQuery("granularity", "day")
		if granularity != "hour" && granularity != "day" && granularity != "week" {
			granularity = "day"
		}
		from, to := parseTimeWindow(c)
		installationID, ok := dashboardScope(c)
		if !ok {
			return
		}
		ctx := c.Request.Context()
		facts, err := queries.MetricsIndividualFacts(ctx, installationID, from, to, granularity)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch individuals."})
			return
		}
		people, err := queries.MetricsPeople(ctx, installationID)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch people."})
			return
		}
		c.JSON(http.StatusOK, dashboardIndividualsResponse{Individuals: dashboardIndividuals(facts, people)})
	}
}

type individualActivity struct {
	requests, cost, passthrough map[int64]float64
	models                      map[string]int64
}

func dashboardIndividuals(facts []turnrecord.TelemetryIndividualFact, people []turnrecord.TelemetryPerson) []dashboardIndividual {
	byID := map[string]*dashboardIndividual{}
	activity := map[string]*individualActivity{}
	individualFor := func(id string, linked bool, displayName, email string) *dashboardIndividual {
		if existing, ok := byID[id]; ok {
			return existing
		}
		created := &dashboardIndividual{PromptTokens: new(int64), ID: id, Linked: linked, DisplayName: displayName, Email: email}
		byID[id] = created
		activity[id] = &individualActivity{
			requests: map[int64]float64{}, cost: map[int64]float64{}, passthrough: map[int64]float64{}, models: map[string]int64{},
		}
		return created
	}
	for _, person := range people {
		individual := individualFor(person.ID, person.Linked, person.DisplayName, person.Email)
		individual.LastRequestAt = formatOptionalTime(person.LastRequestAt)
	}
	for _, fact := range facts {
		individual := individualFor(fact.PersonID, fact.Linked, fact.DisplayName, fact.Email)
		personActivity := activity[fact.PersonID]
		bucket := fact.Bucket.UnixMilli()
		cost := billedCost(fact.TelemetryDashboardFact)
		individual.Requests += fact.RequestCount
		individual.CostUSD += cost
		// Resolve each model's input convention before combining providers.
		if individual.PromptTokens != nil {
			if fact.CacheReadTokens == 0 && fact.CacheCreationTokens == 0 {
				*individual.PromptTokens += fact.InputTokens
			} else if model, ok := catalog.ByID(fact.DecisionModel); ok && len(model.Providers) > 0 {
				*individual.PromptTokens += int64(catalog.PromptTokens(int(fact.InputTokens),
					int(fact.CacheCreationTokens), int(fact.CacheReadTokens), string(model.Providers[0].Provider)))
			} else {
				individual.PromptTokens = nil
			}
		}
		individual.InputTokens += fact.InputTokens
		individual.OutputTokens += fact.OutputTokens
		individual.CacheReadTokens += fact.CacheReadTokens
		individual.CacheCreationTokens += fact.CacheCreationTokens
		personActivity.requests[bucket] += float64(fact.RequestCount)
		personActivity.cost[bucket] += cost
		switch dashboardDecisionType(fact.DecisionType) {
		case dashboardDecisionPassthrough:
			individual.PassthroughRequests += fact.RequestCount
			personActivity.passthrough[bucket] += float64(fact.RequestCount)
		case dashboardDecisionRouterPick:
			personActivity.models[fact.DecisionModel] += fact.RequestCount
		}
	}
	out := make([]dashboardIndividual, 0, len(byID))
	for id, individual := range byID {
		usage := activity[id]
		individual.RequestActivity = activityPoints(usage.requests)
		individual.CostActivity = activityPoints(usage.cost)
		individual.PassthroughActivity = activityPoints(usage.passthrough)
		individual.Models, individual.OtherRequests = topModels(usage.models)
		out = append(out, *individual)
	}
	slices.SortFunc(out, func(a, b dashboardIndividual) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

func activityPoints(values map[int64]float64) []dashboardActivityPoint {
	points := make([]dashboardActivityPoint, 0, len(values))
	for bucket, value := range values {
		points = append(points, dashboardActivityPoint{Time: bucket, Value: value})
	}
	slices.SortFunc(points, func(a, b dashboardActivityPoint) int { return cmp.Compare(a.Time, b.Time) })
	return points
}

func topModels(requestsByModel map[string]int64) ([]dashboardIndividualModel, int64) {
	models := make([]dashboardIndividualModel, 0, len(requestsByModel))
	for model, requests := range requestsByModel {
		models = append(models, dashboardIndividualModel{Model: model, Requests: requests})
	}
	slices.SortFunc(models, func(a, b dashboardIndividualModel) int {
		return cmp.Or(cmp.Compare(b.Requests, a.Requests), cmp.Compare(a.Model, b.Model))
	})
	if len(models) <= individualTopModels {
		return models, 0
	}
	var other int64
	for _, model := range models[individualTopModels:] {
		other += model.Requests
	}
	return models[:individualTopModels], other
}
