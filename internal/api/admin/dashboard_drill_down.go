package admin

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"weave-os/router/internal/telemetry/turnrecord"
)

const drillDownSessionsPerPerson = 100

type dashboardDrillDownModel struct {
	RequestedModel       string   `json:"requested_model"`
	DecisionModel        string   `json:"decision_model"`
	Providers            []string `json:"providers"`
	CatalogCostUSD       float64  `json:"catalog_cost_usd"`
	ComparisonCostUSD    float64  `json:"comparison_cost_usd"`
	Requests             int64    `json:"requests"`
	SubscriptionRequests int64    `json:"subscription_requests"`
}

type dashboardDrillDownSession struct {
	SessionID  string                    `json:"session_id"`
	ClientApp  string                    `json:"client_app"`
	StartedAt  time.Time                 `json:"started_at"`
	FinishedAt time.Time                 `json:"finished_at"`
	Models     []dashboardDrillDownModel `json:"models"`
}

type dashboardDrillDownPerson struct {
	ID           string                      `json:"id"`
	Linked       bool                        `json:"linked"`
	DisplayName  string                      `json:"display_name"`
	Email        string                      `json:"email"`
	SessionCount int                         `json:"session_count"`
	Sessions     []dashboardDrillDownSession `json:"sessions"`
}

type dashboardDrillDownResponse struct {
	ComparisonModel  string                       `json:"comparison_model"`
	ComparisonModels []dashboardComparisonSavings `json:"comparison_models"`
	People           []dashboardDrillDownPerson   `json:"people"`
}

func MetricsDrillDownHandler(queries turnrecord.Queries) gin.HandlerFunc {
	return func(c *gin.Context) {
		group := dashboardMetricGroup(c.Query("group"))
		billing := c.Query("billing")
		if billing != "" && billing != billingAPI && billing != billingSubscription {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "Unsupported billing filter."})
			return
		}
		from, to := parseTimeWindow(c)
		installationID, ok := dashboardScope(c)
		if !ok {
			return
		}
		rows, err := queries.MetricsDrillDown(c.Request.Context(), installationID, from, to)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch drill-down."})
			return
		}
		var models []string
		if raw := c.Query("models"); raw != "" {
			models = strings.Split(raw, ",")
		}
		rows = slices.DeleteFunc(rows, func(row turnrecord.TelemetryDrillDownRow) bool {
			return !drillDownMatches(row, group, c.Query("key"), models, billing, c.Query("routing_state"))
		})
		facts := make([]turnrecord.TelemetryDashboardFact, 0, len(rows))
		for _, row := range rows {
			facts = append(facts, row.TelemetryDashboardFact)
		}
		comparisonModel, comparisonModels := comparisonSavings(facts)
		c.JSON(http.StatusOK, dashboardDrillDownResponse{
			ComparisonModel:  comparisonModel,
			ComparisonModels: comparisonModels,
			People:           drillDownPeople(rows),
		})
	}
}

func drillDownMatches(row turnrecord.TelemetryDrillDownRow, group dashboardMetricGroup, key string, models []string, billing, routingState string) bool {
	if len(models) > 0 && !slices.Contains(models, row.DecisionModel) {
		return false
	}
	if billing != "" && *factGroup(row.TelemetryDashboardFact, dashboardGroupBilling) != billing {
		return false
	}
	if routingState != "" && *factGroup(row.TelemetryDashboardFact, dashboardGroupRoutingState) != routingState {
		return false
	}
	if key == "" {
		return true
	}
	if group == dashboardGroupPerson {
		return row.PersonID == key
	}
	if group == dashboardGroupUserLink {
		return (key == userLinkLinked) == row.Linked
	}
	label := factGroup(row.TelemetryDashboardFact, group)
	return label == nil || *label == key
}

func drillDownPeople(rows []turnrecord.TelemetryDrillDownRow) []dashboardDrillDownPerson {
	rows = collapseTurnTypes(rows)
	people := map[string]*dashboardDrillDownPerson{}
	sessions := map[[2]string]*dashboardDrillDownSession{}
	var order []string
	for _, row := range rows {
		if _, ok := people[row.PersonID]; !ok {
			people[row.PersonID] = &dashboardDrillDownPerson{ID: row.PersonID, Linked: row.Linked, DisplayName: row.DisplayName, Email: row.Email}
			order = append(order, row.PersonID)
		}
		sessionKey := [2]string{row.PersonID, row.SessionID}
		session, ok := sessions[sessionKey]
		if !ok {
			session = &dashboardDrillDownSession{SessionID: row.SessionID, ClientApp: row.ClientApp, StartedAt: row.StartedAt, FinishedAt: row.FinishedAt}
			sessions[sessionKey] = session
		}
		if row.StartedAt.Before(session.StartedAt) {
			session.StartedAt = row.StartedAt
		}
		if row.FinishedAt.After(session.FinishedAt) {
			session.FinishedAt = row.FinishedAt
		}
		var subscriptionRequests int64
		if row.SubscriptionServed {
			subscriptionRequests = row.RequestCount
		}
		session.Models = append(session.Models, dashboardDrillDownModel{
			RequestedModel:       row.RequestedModel,
			DecisionModel:        row.DecisionModel,
			Providers:            row.Providers,
			CatalogCostUSD:       billedCost(row.TelemetryDashboardFact),
			ComparisonCostUSD:    comparisonCost(row.TelemetryDashboardFact),
			Requests:             row.RequestCount,
			SubscriptionRequests: subscriptionRequests,
		})
	}
	for key, session := range sessions {
		people[key[0]].Sessions = append(people[key[0]].Sessions, *session)
	}
	out := make([]dashboardDrillDownPerson, 0, len(order))
	for _, id := range order {
		person := people[id]
		slices.SortFunc(person.Sessions, func(a, b dashboardDrillDownSession) int {
			return b.StartedAt.Compare(a.StartedAt)
		})
		person.SessionCount = len(person.Sessions)
		if len(person.Sessions) > drillDownSessionsPerPerson {
			person.Sessions = person.Sessions[:drillDownSessionsPerPerson]
		}
		out = append(out, *person)
	}
	personCost := func(person dashboardDrillDownPerson) float64 {
		var total float64
		for _, session := range person.Sessions {
			for _, model := range session.Models {
				total += model.CatalogCostUSD
			}
		}
		return total
	}
	slices.SortFunc(out, func(a, b dashboardDrillDownPerson) int {
		return cmp.Compare(personCost(b), personCost(a))
	})
	return out
}

type drillDownRowKey struct {
	personID               string
	sessionID              string
	clientApp              string
	requestedModel         string
	decisionModel          string
	decisionType           string
	comparisonRoutingModel string
	linked                 bool
	subscriptionServed     bool
}

func collapseTurnTypes(rows []turnrecord.TelemetryDrillDownRow) []turnrecord.TelemetryDrillDownRow {
	index := map[drillDownRowKey]int{}
	out := make([]turnrecord.TelemetryDrillDownRow, 0, len(rows))
	for _, row := range rows {
		key := drillDownRowKey{
			personID: row.PersonID, sessionID: row.SessionID, clientApp: row.ClientApp,
			requestedModel: row.RequestedModel, decisionModel: row.DecisionModel, decisionType: row.DecisionType,
			comparisonRoutingModel: row.ComparisonRoutingModel, linked: row.Linked, subscriptionServed: row.SubscriptionServed,
		}
		i, ok := index[key]
		if !ok {
			row.TurnType = ""
			row.Providers = slices.Clone(row.Providers)
			index[key] = len(out)
			out = append(out, row)
			continue
		}
		merged := &out[i]
		merged.RequestCount += row.RequestCount
		merged.InputTokens += row.InputTokens
		merged.OutputTokens += row.OutputTokens
		merged.CacheCreationTokens += row.CacheCreationTokens
		merged.CacheReadTokens += row.CacheReadTokens
		merged.ActualCostUSD += row.ActualCostUSD
		if row.StartedAt.Before(merged.StartedAt) {
			merged.StartedAt = row.StartedAt
		}
		if row.FinishedAt.After(merged.FinishedAt) {
			merged.FinishedAt = row.FinishedAt
		}
		for _, provider := range row.Providers {
			if !slices.Contains(merged.Providers, provider) {
				merged.Providers = append(merged.Providers, provider)
			}
		}
		slices.Sort(merged.Providers)
	}
	return out
}
