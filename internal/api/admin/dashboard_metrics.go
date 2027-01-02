package admin

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
	"time"

	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/telemetry/turnrecord"

	"github.com/gin-gonic/gin"
)

type dashboardMetricType string

const (
	dashboardMetricActiveUsers       dashboardMetricType = "active_users"
	dashboardMetricAPIListPriceSpend dashboardMetricType = "api_list_price_spend"
	dashboardMetricCost              dashboardMetricType = "cost"
	dashboardMetricModelSpend        dashboardMetricType = "model_spend"
	dashboardMetricModelUsage        dashboardMetricType = "model_usage"
)

type dashboardMetricGroup string

const (
	dashboardGroupNone         dashboardMetricGroup = ""
	dashboardGroupBilling      dashboardMetricGroup = "billing"
	dashboardGroupCostType     dashboardMetricGroup = "cost_type"
	dashboardGroupDecisionType dashboardMetricGroup = "decision_type"
	dashboardGroupModel        dashboardMetricGroup = "model"
	dashboardGroupRoutingState dashboardMetricGroup = "routing_state"
	dashboardGroupTurnType     dashboardMetricGroup = "turn_type"
	dashboardGroupUserLink     dashboardMetricGroup = "user_link"
	dashboardGroupPerson       dashboardMetricGroup = "person"
)

type dashboardDecisionType string

const (
	dashboardDecisionPassthrough dashboardDecisionType = "passthrough"
	dashboardDecisionRouterPick  dashboardDecisionType = "router_pick"
)

const (
	costTypeActual          = "Actual cost"
	costTypeComparison      = "Expensive model cost"
	billingSubscription     = "subscription"
	billingAPI              = "api"
	routingStateRouted      = "routed"
	routingStatePassthrough = "passthrough"
	turnTypeWork            = "work"
	turnTypeSubAgents       = "sub_agents"
	turnTypeBackground      = "background"
	turnTypeUnclassified    = "unclassified"
	userLinkLinked          = "linked"
	userLinkUnlinked        = "unlinked"
)

var turnTypeLabels = map[turntype.TurnType]string{
	turntype.MainLoop:         turnTypeWork,
	turntype.ToolResult:       turnTypeWork,
	turntype.SubAgentDispatch: turnTypeSubAgents,
	turntype.Compaction:       turnTypeBackground,
	turntype.Probe:            turnTypeBackground,
	turntype.TitleGen:         turnTypeBackground,
	turntype.Recap:            turnTypeBackground,
	turntype.Classifier:       turnTypeBackground,
}

func turnTypeLabel(turnType string) string {
	if label, ok := turnTypeLabels[turntype.TurnType(turnType)]; ok {
		return label
	}
	return turnTypeUnclassified
}

const totalGranularity = "total"

type dashboardPoint struct {
	Time  *int64  `json:"time"`
	Group *string `json:"group"`
	Value float64 `json:"value"`
}

type dashboardSeriesResponse struct {
	Values []dashboardPoint `json:"values"`
}

type dashboardReportSummaryResponse struct {
	RequestCount      int64                        `json:"request_count"`
	TotalTokens       int64                        `json:"total_tokens"`
	TotalCostUSD      float64                      `json:"total_cost_usd"`
	ComparisonModel   string                       `json:"comparison_model"`
	ComparisonModels  []dashboardComparisonSavings `json:"comparison_models"`
	ComparisonCostUSD float64                      `json:"comparison_cost_usd"`
	SavingsUSD        float64                      `json:"savings_usd"`
	LastRequestAt     *string                      `json:"last_request_at"`
}

type dashboardComparisonSavings struct {
	ComparisonModel   string  `json:"comparison_model"`
	ComparisonCostUSD float64 `json:"comparison_cost_usd"`
	SavingsUSD        float64 `json:"savings_usd"`
}

func MetricsSeriesHandler(queries turnrecord.Queries) gin.HandlerFunc {
	return func(c *gin.Context) {
		metric := dashboardMetricType(c.Query("type"))
		group := dashboardMetricGroup(c.Query("group"))
		if !validDashboardSeries(metric, group) {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "Unsupported metric type or group."})
			return
		}
		billing := c.Query("billing")
		if billing != "" && (metric == dashboardMetricActiveUsers || (billing != billingAPI && billing != billingSubscription)) {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "Unsupported billing filter."})
			return
		}
		granularity := c.DefaultQuery("granularity", "day")
		collapseBuckets := granularity == totalGranularity
		if collapseBuckets || (granularity != "hour" && granularity != "day" && granularity != "week") {
			granularity = "day"
		}
		from, to := parseTimeWindow(c)
		installationID, ok := dashboardScope(c)
		if !ok {
			return
		}

		ctx := c.Request.Context()
		var points []dashboardPoint
		if metric == dashboardMetricActiveUsers {
			activeUsersGranularity := granularity
			if collapseBuckets {
				activeUsersGranularity = totalGranularity
			}
			users, err := queries.MetricsActiveUsers(ctx, installationID, from, to, activeUsersGranularity)
			if err != nil {
				c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch active users."})
				return
			}
			points = activeUserPoints(users, group, collapseBuckets)
		} else {
			facts, err := queries.MetricsDashboardFacts(ctx, installationID, from, to, granularity)
			if err != nil {
				c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch metric series."})
				return
			}
			points = factPoints(factsInGroup(facts, dashboardGroupBilling, billing), metric, group, collapseBuckets)
		}
		c.JSON(http.StatusOK, dashboardSeriesResponse{Values: points})
	}
}

func MetricsReportSummaryHandler(queries turnrecord.Queries) gin.HandlerFunc {
	return func(c *gin.Context) {
		from, to := parseTimeWindow(c)
		installationID, ok := dashboardScope(c)
		if !ok {
			return
		}
		routingState := c.Query("routing_state")
		if routingState != "" && routingState != routingStateRouted && routingState != routingStatePassthrough {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "Unsupported routing_state."})
			return
		}
		facts, err := queries.MetricsDashboardFacts(c.Request.Context(), installationID, from, to, "hour")
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch summary."})
			return
		}
		c.JSON(http.StatusOK, reportSummary(factsInGroup(facts, dashboardGroupRoutingState, routingState)))
	}
}

type dashboardPerson struct {
	ID            string  `json:"id"`
	Linked        bool    `json:"linked"`
	DisplayName   string  `json:"display_name"`
	Email         string  `json:"email"`
	LastRequestAt *string `json:"last_request_at"`
}

type dashboardPeopleResponse struct {
	People []dashboardPerson `json:"people"`
}

func MetricsPeopleHandler(queries turnrecord.Queries) gin.HandlerFunc {
	return func(c *gin.Context) {
		installationID, ok := dashboardScope(c)
		if !ok {
			return
		}
		people, err := queries.MetricsPeople(c.Request.Context(), installationID)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch people."})
			return
		}
		peopleResponse := make([]dashboardPerson, 0, len(people))
		for _, person := range people {
			row := dashboardPerson{ID: person.ID, Linked: person.Linked, DisplayName: person.DisplayName, Email: person.Email}
			row.LastRequestAt = formatOptionalTime(person.LastRequestAt)
			peopleResponse = append(peopleResponse, row)
		}
		c.JSON(http.StatusOK, dashboardPeopleResponse{People: peopleResponse})
	}
}

func dashboardScope(c *gin.Context) (installationID string, ok bool) {
	allInstallations, installationID, ok := metricsScope(c)
	if allInstallations {
		return "", ok
	}
	return installationID, ok
}

func validDashboardSeries(metric dashboardMetricType, group dashboardMetricGroup) bool {
	switch metric {
	case dashboardMetricActiveUsers:
		return group == dashboardGroupNone || group == dashboardGroupUserLink
	case dashboardMetricCost:
		return group == dashboardGroupNone || group == dashboardGroupCostType || group == dashboardGroupRoutingState
	case dashboardMetricModelUsage, dashboardMetricModelSpend, dashboardMetricAPIListPriceSpend:
		switch group {
		case dashboardGroupNone, dashboardGroupModel, dashboardGroupBilling, dashboardGroupDecisionType, dashboardGroupRoutingState, dashboardGroupTurnType:
			return true
		case dashboardGroupCostType, dashboardGroupUserLink, dashboardGroupPerson:
			return false
		}
	}
	return false
}

func factsInGroup(facts []turnrecord.TelemetryDashboardFact, group dashboardMetricGroup, label string) []turnrecord.TelemetryDashboardFact {
	if label == "" {
		return facts
	}
	return slices.DeleteFunc(facts, func(fact turnrecord.TelemetryDashboardFact) bool {
		return *factGroup(fact, group) != label
	})
}

func reportSummary(facts []turnrecord.TelemetryDashboardFact) dashboardReportSummaryResponse {
	var summary dashboardReportSummaryResponse
	summary.ComparisonModel, summary.ComparisonModels = comparisonSavings(facts)
	var last time.Time
	for _, fact := range facts {
		summary.RequestCount += fact.RequestCount
		summary.TotalTokens += fact.InputTokens + fact.OutputTokens
		summary.TotalCostUSD += billedCost(fact)
		summary.ComparisonCostUSD += comparisonCost(fact)
		if fact.Bucket.After(last) {
			last = fact.Bucket
		}
	}
	summary.SavingsUSD = summary.ComparisonCostUSD - summary.TotalCostUSD
	if !last.IsZero() {
		summary.LastRequestAt = formatOptionalTime(&last)
	}
	return summary
}

func billedCost(fact turnrecord.TelemetryDashboardFact) float64 {
	if fact.SubscriptionServed {
		return 0
	}
	return fact.ActualCostUSD
}

func comparisonCost(fact turnrecord.TelemetryDashboardFact) float64 {
	if fact.SubscriptionServed {
		return 0
	}
	if dashboardDecisionType(fact.DecisionType) != dashboardDecisionRouterPick {
		return fact.ActualCostUSD
	}
	modelID, _ := policy.SavingsComparisonFor(router.RoutingModel(fact.ComparisonRoutingModel))
	if cost, ok := catalogCost(modelID, fact); ok {
		return cost
	}
	return fact.ActualCostUSD
}

func comparisonSavings(facts []turnrecord.TelemetryDashboardFact) (label string, breakdown []dashboardComparisonSavings) {
	byLabel := map[string]*dashboardComparisonSavings{}
	for _, fact := range facts {
		_, factLabel := policy.SavingsComparisonFor(router.RoutingModel(fact.ComparisonRoutingModel))
		savings, ok := byLabel[factLabel]
		if !ok {
			savings = &dashboardComparisonSavings{ComparisonModel: factLabel}
			byLabel[factLabel] = savings
		}
		comparison := comparisonCost(fact)
		savings.ComparisonCostUSD += comparison
		savings.SavingsUSD += comparison - billedCost(fact)
	}
	breakdown = make([]dashboardComparisonSavings, 0, len(byLabel))
	for _, savings := range byLabel {
		breakdown = append(breakdown, *savings)
	}
	slices.SortFunc(breakdown, func(a, b dashboardComparisonSavings) int {
		return cmp.Compare(a.ComparisonModel, b.ComparisonModel)
	})
	switch len(breakdown) {
	case 0:
		return policy.SavingsComparisonModelLabel, breakdown
	case 1:
		return breakdown[0].ComparisonModel, breakdown
	}
	labels := make([]string, 0, len(breakdown))
	for _, savings := range breakdown {
		labels = append(labels, savings.ComparisonModel)
	}
	return "mixed (" + strings.Join(labels, " / ") + ")", breakdown
}

func listPriceCost(fact turnrecord.TelemetryDashboardFact) float64 {
	if cost, ok := catalogCost(fact.DecisionModel, fact); ok {
		return cost
	}
	return fact.ActualCostUSD
}

func catalogCost(modelID string, fact turnrecord.TelemetryDashboardFact) (float64, bool) {
	model, ok := catalog.ByID(modelID)
	if !ok || len(model.Providers) == 0 {
		return 0, false
	}
	binding := model.Providers[0]
	provider := string(binding.Provider)
	price := binding.Price
	price.LongContext = nil
	input, cacheCreation, cacheRead := int(fact.InputTokens), int(fact.CacheCreationTokens), int(fact.CacheReadTokens)
	inputCost := catalog.EffectiveInputCost(input, cacheCreation, cacheRead, price, provider, catalog.UsageModifiers{})
	prompt := catalog.PromptTokens(input, cacheCreation, cacheRead, provider)
	return inputCost + catalog.EffectiveOutputCost(prompt, int(fact.OutputTokens), price, catalog.UsageModifiers{}), true
}

func factGroup(fact turnrecord.TelemetryDashboardFact, group dashboardMetricGroup) *string {
	var label string
	switch group {
	case dashboardGroupModel:
		label = fact.DecisionModel
	case dashboardGroupBilling:
		label = billingAPI
		if fact.SubscriptionServed {
			label = billingSubscription
		}
	case dashboardGroupDecisionType:
		label = fact.DecisionType
	case dashboardGroupRoutingState:
		label = routingStateRouted
		if dashboardDecisionType(fact.DecisionType) == dashboardDecisionPassthrough {
			label = routingStatePassthrough
		}
	case dashboardGroupTurnType:
		label = turnTypeLabel(fact.TurnType)
	default:
		return nil
	}
	return &label
}

func factValue(fact turnrecord.TelemetryDashboardFact, metric dashboardMetricType) float64 {
	switch metric {
	case dashboardMetricModelUsage:
		return float64(fact.RequestCount)
	case dashboardMetricAPIListPriceSpend:
		return listPriceCost(fact)
	default:
		return billedCost(fact)
	}
}

func factPoints(facts []turnrecord.TelemetryDashboardFact, metric dashboardMetricType, group dashboardMetricGroup, collapseBuckets bool) []dashboardPoint {
	accumulator := newPointAccumulator(collapseBuckets)
	for _, fact := range facts {
		if metric == dashboardMetricCost && group == dashboardGroupCostType {
			actual, comparison := costTypeActual, costTypeComparison
			accumulator.add(fact.Bucket, &actual, billedCost(fact))
			accumulator.add(fact.Bucket, &comparison, comparisonCost(fact))
			continue
		}
		accumulator.add(fact.Bucket, factGroup(fact, group), factValue(fact, metric))
	}
	return accumulator.points()
}

func activeUserPoints(users []turnrecord.TelemetryActiveUsers, group dashboardMetricGroup, collapseBuckets bool) []dashboardPoint {
	accumulator := newPointAccumulator(collapseBuckets)
	for _, row := range users {
		var label *string
		if group == dashboardGroupUserLink {
			link := userLinkUnlinked
			if row.Linked {
				link = userLinkLinked
			}
			label = &link
		}
		accumulator.add(row.Bucket, label, float64(row.UserCount))
	}
	return accumulator.points()
}

type pointKey struct {
	time  int64
	group string
}

type pointAccumulator struct {
	collapseBuckets bool
	order           []pointKey
	groups          map[pointKey]*string
	values          map[pointKey]float64
}

func newPointAccumulator(collapseBuckets bool) *pointAccumulator {
	return &pointAccumulator{collapseBuckets: collapseBuckets, groups: map[pointKey]*string{}, values: map[pointKey]float64{}}
}

func (a *pointAccumulator) add(bucket time.Time, group *string, value float64) {
	key := pointKey{}
	if !a.collapseBuckets {
		key.time = bucket.UnixMilli()
	}
	if group != nil {
		key.group = *group
	}
	if _, seen := a.values[key]; !seen {
		a.order = append(a.order, key)
		a.groups[key] = group
	}
	a.values[key] += value
}

func (a *pointAccumulator) points() []dashboardPoint {
	slices.SortStableFunc(a.order, func(x, y pointKey) int {
		return cmp.Or(cmp.Compare(x.time, y.time), cmp.Compare(x.group, y.group))
	})
	points := make([]dashboardPoint, 0, len(a.order))
	for _, key := range a.order {
		point := dashboardPoint{Group: a.groups[key], Value: a.values[key]}
		if !a.collapseBuckets {
			bucket := key.time
			point.Time = &bucket
		}
		points = append(points, point)
	}
	return points
}
