package server

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"weave-os/router/internal/analytics"
	"weave-os/router/internal/api/admin"
	analyticsapi "weave-os/router/internal/api/analytics"
	anthropicapi "weave-os/router/internal/api/anthropic"
	classifierapi "weave-os/router/internal/api/classifier"
	feedbackapi "weave-os/router/internal/api/feedback"
	openaiapi "weave-os/router/internal/api/openai"
	subscriptionsapi "weave-os/router/internal/api/subscriptions"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/feedback"
	"weave-os/router/internal/policyclient"
	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/escalation/floor"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/taskdomain"
	"weave-os/router/internal/server/middleware"
	"weave-os/router/internal/subscriptions"
	"weave-os/router/internal/subscriptions/entitlement"
	"weave-os/router/internal/telemetry/capture"
	"weave-os/router/internal/telemetry/turnrecord"
	"weave-os/router/internal/trafficcapture"

	"github.com/gin-gonic/gin"
)

const (
	healthTimeout    = 1 * time.Second
	readinessTimeout = 2 * time.Second
	startupTimeout   = 2 * time.Second
	validateTimeout  = 5 * time.Second

	messagesTimeout            = 600 * time.Second
	chatCompletionTimeout      = 600 * time.Second
	passthroughTimeout         = 10 * time.Second
	routeTimeout               = 5 * time.Second
	adminTimeout               = 10 * time.Second
	subscriptionAccountTimeout = 30 * time.Second
	catalogModelsTimeout       = policyclient.DefaultTimeout * 2
	modelPreparationTimeout    = 10 * time.Second
	feedbackTimeout            = 5 * time.Second
	sessionCostTimeout         = 5 * time.Second
	analyticsTimeout           = 60 * time.Second
)

type DeploymentMode string

const (
	DeploymentModeSelfHosted DeploymentMode = "selfhosted"
	DeploymentModeManaged    DeploymentMode = "managed"
)

func Register(engine *gin.Engine, authSvc *auth.Service, services Services, hmmModels admin.HMMRosterSource, mode DeploymentMode, readinessChecker admin.HealthChecker, hmmRosterSources map[router.Strategy]policy.RosterSource, analyticsSvc *analytics.Service) {
	RegisterWithFeatures(engine, authSvc, services, hmmModels, mode, nil, readinessChecker, hmmRosterSources, analyticsSvc, Features{})
}

func ParseDefaultStrategy(raw string) (router.Strategy, error) {
	strategy := router.NormalizeStrategy(raw)
	if strategy == "" {
		return router.DefaultStrategy, nil
	}
	if !router.SelectableAsDefault(strategy) {
		return "", fmt.Errorf("ROUTER_DEFAULT_STRATEGY=%q is not a valid deployment default: beta and classifier lanes are opt-in per installation", raw)
	}
	return strategy, nil
}

type Features struct {
	StartupDatabasePing           func(context.Context) error
	TrafficCapture                trafficcapture.Recorder
	PolicyPinEnabled              bool
	ServingAdmission              *middleware.ServingAdmissionConfig
	TestPlans                     *policyregistry.TestPlanTools
	SubscriberAllowance           *entitlement.Service
	SubscriptionPoolsEnabled      bool
	SubscriptionLogins            admin.SubscriptionLoginFlow
	SubscriptionRefresh           subscriptions.AccountRefresher
	PolicyStatus                  admin.PolicyStatusSource
	Version                       admin.VersionDetails
	UIDisabled                    bool
	RoutingDistribution           admin.DistributionRosterSource
	RosterCatalogID               func(string) string
	TaskDomainPreview             taskdomain.Previewer
	SeatUsage                     admin.SeatUsageReader
	SubscriptionCoverage          credentials.SubscriptionCoverage
	CustomerFunding               credentials.CustomerFunding
	DefaultStrategy               router.Strategy
	InternalServiceToken          string
	Admin                         admin.Config
	ContentCaptureMode            capture.Mode
	TelemetryQueries              turnrecord.Queries
	FeedbackLinks                 *feedback.Links
	EscalationAdmin               admin.EscalationAdmin
	UsageAnalytics                *analytics.UsageService
	RouteRateLimiter              middleware.RouteRateLimiter
	RouteDefaultRequestsPerMinute int
}

func registerAnalytics(engine *gin.Engine, authSvc *auth.Service, analyticsSvc *analytics.Service, features Features) {
	if analyticsSvc != nil {
		analyticsGroup := engine.Group("/v1/analytics",
			middleware.WithTimeout(analyticsTimeout),
			middleware.WithAnalyticsDeprecation(),
			middleware.WithAnalyticsKey(authSvc),
			middleware.WithAnalyticsRateLimit(middleware.AnalyticsRequestsPerMinute),
		)
		analyticsGroup.GET("/routing-decisions", analyticsapi.RoutingDecisionsHandler(analyticsSvc))
		analyticsGroup.GET("/models", analyticsapi.ModelsHandler())
		analyticsGroup.GET("/schema", analyticsapi.SchemaHandler())
	}
	if features.InternalServiceToken != "" && features.UsageAnalytics != nil {
		internalAnalytics := engine.Group("/internal/v1/analytics", middleware.WithTimeout(analyticsTimeout), middleware.WithInternalServiceAuth(features.InternalServiceToken))
		internalAnalytics.GET("/usage", analyticsapi.UsageHandler(features.UsageAnalytics))
	}
}

func registerInternalEscalation(internalGroup *gin.RouterGroup, escalationAdmin admin.EscalationAdmin) {
	if escalationAdmin == nil {
		escalationAdmin = &floor.Admin{}
	}
	internalGroup.GET("/escalation/sessions", admin.InternalLLMEscalationSessionsHandler(escalationAdmin))
	internalGroup.GET("/escalation/dashboard", admin.InternalEscalationDashboardHandler(escalationAdmin))
	internalGroup.GET("/escalation/sessions/:scope", admin.InternalLLMEscalationSessionHandler(escalationAdmin))
	internalGroup.GET("/escalation/config/:installationID", admin.InternalEscalationConfigurationHandler(escalationAdmin))
	internalGroup.PUT("/escalation/config/:installationID", admin.InternalUpdateEscalationConfigurationHandler(escalationAdmin))
}

func (f Features) defaultStrategy() router.Strategy {
	if f.DefaultStrategy == "" {
		return router.DefaultStrategy
	}
	return f.DefaultStrategy
}

func registerValidate(adminAuthed *gin.RouterGroup, authSvc *auth.Service, billingSvc *billing.Service, features Features) {
	adminAuthed.GET("/validate", admin.ValidateHandler)
	for surface, routePath := range map[string]string{"messages": requestcontext.RoutePathMessages, "responses": requestcontext.RoutePathResponses} {
		var fundingCheck []gin.HandlerFunc
		if features.SubscriberAllowance != nil {
			fundingCheck = append(fundingCheck, middleware.WithCallerSubscriber(authSvc), middleware.WithSubscriberAllowance(features.SubscriberAllowance, middleware.CoverageForRoute(routePath, features.SubscriptionCoverage)))
		}
		if billingSvc != nil {
			funding := middleware.FundingForRoute(routePath, features.CustomerFunding)
			fundingCheck = append(fundingCheck, middleware.WithBalanceCheck(billingSvc, billing.MinBalanceMicros, funding), middleware.RequireFundingWhenCreditsDenied(funding))
		}
		adminAuthed.GET("/validate/funding/"+surface, append(fundingCheck, admin.FundingDryRunPassedHandler)...)
	}
}

func exposeRouterHeaders() gin.HandlerFunc {
	headers := strings.Join([]string{
		requestcontext.HeaderRouterDecision,
		requestcontext.HeaderRouterForceModelSkipped,
		requestcontext.HeaderRouterProvider,
		requestcontext.HeaderRouterModel,
		requestcontext.HeaderRouterContextWindow,
		requestcontext.HeaderRouterFallbackFrom,
		requestcontext.HeaderRouterFallbackAttempt,
		requestcontext.HeaderRouterCostUSD,
		requestcontext.HeaderRouterCostInputUSD,
		requestcontext.HeaderRouterCostOutputUSD,
		requestcontext.HeaderRouterCacheReadTokens,
		requestcontext.HeaderRouterCacheCreationTokens,
	}, ", ")
	return func(c *gin.Context) {
		c.Header("Access-Control-Expose-Headers", headers)
		c.Next()
	}
}

func RegisterWithFeatures(engine *gin.Engine, authSvc *auth.Service, services Services, hmmModels admin.HMMRosterSource, mode DeploymentMode, billingSvc *billing.Service, readinessChecker admin.HealthChecker, hmmRosterSources map[router.Strategy]policy.RosterSource, analyticsSvc *analytics.Service, features Features) {
	engine.Use(exposeRouterHeaders())
	if features.TrafficCapture != nil {
		engine.Use(middleware.WithTrafficCapture(features.TrafficCapture))
	}
	engine.Use(gin.Recovery())
	byokRequiresOptIn := mode == DeploymentModeManaged
	var policyPinMiddleware []gin.HandlerFunc
	if features.PolicyPinEnabled {
		policyPinMiddleware = []gin.HandlerFunc{middleware.WithPolicyPinOverride()}
	}
	var subscriberAllowanceMiddleware []gin.HandlerFunc
	var subscriberProductScopeMiddleware []gin.HandlerFunc
	if features.SubscriberAllowance != nil {
		subscriberAllowanceMiddleware = []gin.HandlerFunc{middleware.WithCallerSubscriber(authSvc), middleware.WithSubscriberAllowance(features.SubscriberAllowance, features.SubscriptionCoverage)}
		subscriberProductScopeMiddleware = []gin.HandlerFunc{middleware.WithCallerSubscriber(authSvc), middleware.WithSubscriberProductScope(features.SubscriberAllowance)}
	}
	var servingAdmissionMiddleware []gin.HandlerFunc
	if features.ServingAdmission != nil {
		servingAdmissionMiddleware = []gin.HandlerFunc{middleware.WithServingAdmission(features.ServingAdmission)}
		engine.POST(policyregistry.WorkerValidationPath, middleware.WithTimeout(30*time.Second), middleware.WithInternalServiceAuth(features.InternalServiceToken), middleware.ServingValidationHandler(features.ServingAdmission))
	}
	var discoveryMiddleware []gin.HandlerFunc
	if features.ServingAdmission != nil {
		discoveryMiddleware = append(discoveryMiddleware, middleware.WithAuth(authSvc, byokRequiresOptIn, features.ServingAdmission))
		discoveryMiddleware = append(discoveryMiddleware, servingAdmissionMiddleware...)
	}
	discovery := engine.Group("", discoveryMiddleware...)
	if features.ServingAdmission != nil && mode == DeploymentModeManaged {
		discovery.POST("/v1/router/models/:model/prepare", middleware.WithTimeout(modelPreparationTimeout), classifierapi.PrepareModelHandler(services.ModelPreparer))
		discovery.GET("/v1/router/models/:model/prepare/:operation", middleware.WithTimeout(modelPreparationTimeout), classifierapi.PrepareModelHandler(services.ModelPreparer))
	}
	if features.ServingAdmission != nil {
		discovery.GET("/v1/test-plan/validate", middleware.WithTimeout(catalogModelsTimeout), admin.TestPlanValidationHandler)
	}

	engine.GET("/livez", middleware.WithTimeout(healthTimeout), admin.HealthHandler)
	engine.GET("/health", middleware.WithTimeout(healthTimeout), admin.HealthHandler)
	engine.GET("/readyz", middleware.WithTimeout(readinessTimeout), admin.ReadinessHandler(readinessChecker))
	engine.GET("/startupz", middleware.WithTimeout(startupTimeout), admin.StartupHandler(features.StartupDatabasePing))

	engine.GET("/v1/version", middleware.WithTimeout(healthTimeout), admin.VersionHandler(features.PolicyStatus, features.Version))
	routingCatalog := services.RoutingCatalog
	registeredStrategies, strategyAvailability := registeredStrategyAvailability(routingCatalog)
	defaultStrategy := middleware.NormalizeRouterStrategyDefault(features.defaultStrategy(), registeredStrategies...)
	discovery.GET(
		"/v1/router/policies",
		middleware.WithTimeout(healthTimeout),
		admin.PolicyCatalogHandler(routingCatalog, defaultStrategy),
	)

	if hmmModels != nil {
		engine.GET("/v1/router/models", middleware.WithTimeout(catalogModelsTimeout), admin.CatalogModelsHandler(hmmModels))
	}

	registerStrategyDiscovery(discovery, hmmRosterSources, features)

	if internalToken := features.InternalServiceToken; internalToken != "" {
		internalGroup := engine.Group("/internal/v1", middleware.WithTimeout(adminTimeout), middleware.WithInternalServiceAuth(internalToken))
		if features.TestPlans != nil {
			internalGroup.GET("/test-plans/identities", admin.InternalTestPlanIdentitiesHandler(features.TestPlans))
			internalGroup.POST("/test-plans/preview", admin.InternalTestPlanPreviewHandler(features.TestPlans))
			internalGroup.POST("/test-plans/prepare", admin.InternalTestPlanPrepareHandler(features.TestPlans))
			internalGroup.DELETE("/test-plans/launches/:id", admin.InternalTestPlanRevokeHandler(features.TestPlans))
		}
		internalGroup.POST("/provider-keys/models", admin.InternalListUpstreamModelsHandler(authSvc, services.UpstreamModels))
		registerInternalInstallationAdmin(internalGroup, authSvc)
		registerInternalSubscriptions(engine, internalGroup, authSvc, features, internalToken)

		internalGroup.GET("/inference-policies", admin.InternalInferencePoliciesHandler(services.InferencePlans))
		internalGroup.GET("/inference-policies/deployment", admin.InternalInferenceDeploymentHandler(services.InferencePlans))
		internalGroup.POST("/inference-policies/resolve", admin.InternalInferenceResolveHandler(services.InferencePlans))
		if features.TaskDomainPreview != nil {
			internalGroup.POST("/task-domain/preview", admin.InternalTaskDomainPreviewHandler(features.TaskDomainPreview))
		}
		registerInternalEscalation(internalGroup, features.EscalationAdmin)
	}

	adminAuthed := engine.Group("", middleware.WithTimeout(validateTimeout), middleware.WithAuth(authSvc, byokRequiresOptIn, features.ServingAdmission))
	threadHandlers := []gin.HandlerFunc{middleware.WithTimeout(validateTimeout), middleware.WithAuth(authSvc, byokRequiresOptIn, features.ServingAdmission)}
	threadHandlers = append(threadHandlers, servingAdmissionMiddleware...)
	threadHandlers = append(threadHandlers, classifierapi.StartThreadHandler(services.ClassifierThreads))
	engine.POST("/v1/router/threads", threadHandlers...)
	adminAuthed.Use(servingAdmissionMiddleware...)
	registerValidate(adminAuthed, authSvc, billingSvc, features)
	adminAuthed.POST("/v1/client-events", admin.ClientEventHandler(authSvc))
	if authSvc.SubscriptionAccountsEnabled() {
		subscriptionGroup := engine.Group("/v1", middleware.WithTimeout(subscriptionAccountTimeout), middleware.WithAuth(authSvc, byokRequiresOptIn, features.ServingAdmission))
		subscriptionGroup.Use(servingAdmissionMiddleware...)
		subscriptionsapi.Register(subscriptionGroup, authSvc)
	}

	if mode == DeploymentModeSelfHosted && !features.UIDisabled {
		engine.GET("/", func(c *gin.Context) { c.Redirect(http.StatusFound, "/ui") })
		registerUIStatic(engine, "./assets/ui")

		authPublic := engine.Group("/admin/v1/auth", middleware.WithTimeout(adminTimeout))
		authPublic.POST("/login", admin.LoginHandler(authSvc, features.Admin))
		authPublic.POST("/logout", admin.LogoutHandler(features.Admin))
		authPublic.GET("/me", admin.MeHandler(authSvc, features.Admin))

		metrics := engine.Group("/admin/v1", middleware.WithTimeout(adminTimeout), middleware.WithAdminOrAuth(authSvc, byokRequiresOptIn))
		metrics.GET("/metrics/summary", admin.MetricsSummaryHandler(features.TelemetryQueries))
		metrics.GET("/metrics/timeseries", admin.MetricsTimeseriesHandler(features.TelemetryQueries))
		metrics.GET("/metrics/details", admin.MetricsDetailsHandler(features.TelemetryQueries))
		metrics.GET("/metrics/model-breakdown", admin.MetricsModelBreakdownHandler(features.TelemetryQueries))
		metrics.GET("/metrics/series", admin.MetricsSeriesHandler(features.TelemetryQueries))
		metrics.GET("/metrics/report-summary", admin.MetricsReportSummaryHandler(features.TelemetryQueries))
		metrics.GET("/metrics/people", admin.MetricsPeopleHandler(features.TelemetryQueries))
		metrics.GET("/metrics/drill-down", admin.MetricsDrillDownHandler(features.TelemetryQueries))
		metrics.GET("/metrics/individuals", admin.MetricsIndividualsHandler(features.TelemetryQueries))
		metrics.GET("/subscription-pool", admin.SubscriptionPoolHandler(features.TelemetryQueries, features.SubscriptionPoolsEnabled, time.Now))

		mgmt := engine.Group("/admin/v1", middleware.WithTimeout(adminTimeout), middleware.WithAdminOnly(authSvc))
		mgmt.GET("/keys", admin.ListAPIKeysHandler(authSvc))
		mgmt.POST("/keys", admin.IssueAPIKeyHandler(authSvc))
		mgmt.POST("/keys/:id/rotate", admin.RotateAPIKeyHandler(authSvc))
		mgmt.DELETE("/keys/:id", admin.DeleteAPIKeyHandler(authSvc))
		mgmt.GET("/provider-keys", admin.ListExternalKeysHandler(authSvc))
		mgmt.POST("/provider-keys", admin.UpsertExternalKeyHandler(authSvc, hmmModels, features.Admin))
		mgmt.PUT("/provider-keys/:id/model-aliases", admin.UpdateExternalKeyAliasesHandler(authSvc, hmmModels))
		mgmt.PUT("/provider-keys/:id/funding-priority", admin.UpdateExternalKeyFundingPriorityHandler(authSvc))
		mgmt.GET("/provider-keys/:id/models", admin.ListUpstreamModelsHandler(authSvc, services.UpstreamModels))
		mgmt.POST("/provider-keys/discover-models", admin.DiscoverModelsHandler(services.UpstreamModels))
		mgmt.DELETE("/provider-keys/:id", admin.DeleteExternalKeyHandler(authSvc))
		mgmt.GET("/config", admin.ConfigHandler(features.Admin))
		mgmt.GET("/onboarding", admin.OnboardingHandler(authSvc))
		mgmt.GET("/routing-preferences", admin.GetRoutingPreferencesHandler(authSvc))
		mgmt.PUT("/routing-preferences", admin.UpdateRoutingPreferencesHandler(authSvc))
		mgmt.GET("/content-capture", admin.GetContentCaptureHandler(authSvc, features.ContentCaptureMode))
		mgmt.PUT("/content-capture", admin.UpdateContentCaptureHandler(authSvc, features.ContentCaptureMode))
		registerInstallationModelRoutes(mgmt, authSvc, hmmModels, services.ResolveModelName)
		if hmmModels != nil {
			mgmt.GET("/excluded-models", admin.GetExcludedModelsHandler(authSvc, routingCatalog))
			mgmt.PUT("/excluded-models", admin.UpdateExcludedModelsHandler(authSvc, routingCatalog))
			mgmt.GET("/allowed-models", admin.GetAllowedModelsHandler(authSvc))
			mgmt.PUT("/allowed-models", admin.UpdateAllowedModelsHandler(authSvc, routingCatalog))
			registerInstallationProviderRoutes(mgmt, authSvc, hmmModels, routingCatalog)
		}
	}

	messagesMiddleware := []gin.HandlerFunc{
		middleware.WithTimingEntry(),
		middleware.WithTimeout(messagesTimeout),
		middleware.WithAuth(authSvc, byokRequiresOptIn, features.ServingAdmission),
	}
	messagesMiddleware = append(messagesMiddleware, servingAdmissionMiddleware...)
	messagesMiddleware = append(messagesMiddleware, middleware.WithAgentShadowEvaluation())
	messagesMiddleware = append(messagesMiddleware, subscriberAllowanceMiddleware...)
	if billingSvc != nil {
		messagesMiddleware = append(messagesMiddleware,
			middleware.WithBillingSpan(),
			middleware.WithBalanceCheck(billingSvc, billing.MinBalanceMicros, features.CustomerFunding),
			middleware.WithAPIKeySpendCap(billingSvc, features.CustomerFunding),
			middleware.WithDelegatedSpendCap(billingSvc, features.CustomerFunding),
			middleware.WithOrgMonthlySpendCap(billingSvc, features.CustomerFunding),
			middleware.WithBillingSpanEnd(),
		)
	}
	messagesMiddleware = append(messagesMiddleware,
		middleware.WithRouterStrategyDefault(defaultStrategy, strategyAvailability, registeredStrategies...),
		middleware.WithPolicyDebugOverride(), middleware.WithFlagOverridesHeader(authSvc),
		middleware.WithAllowedModelsOverride(services.AllowedModelsHeader, services.ParseAllowedModelsHeader),
		middleware.RejectDelegatedSessionModelScope(),
		middleware.WithRoutingKnobsOverride(),
		middleware.WithForceEffortOverride(),
	)
	messagesMiddleware = append(messagesMiddleware, policyPinMiddleware...)
	messagesMiddleware = append(messagesMiddleware, middleware.WithClassifierThread(services.ClassifierThreadAdmission, strategyAvailability))
	messagesGroup := engine.Group("", messagesMiddleware...)
	messagesGroup.POST("/v1/messages", anthropicapi.MessagesHandler(services.Messages, authSvc, services.ErrorVocab))
	messagesGroup.POST("/v1/route/handoff", anthropicapi.PrepareHandoffHandler(services.Messages, authSvc, services.ErrorVocab))

	chatCompletionMiddleware := []gin.HandlerFunc{
		middleware.WithTimingEntry(),
		middleware.WithTimeout(chatCompletionTimeout),
		middleware.WithAuth(authSvc, byokRequiresOptIn, features.ServingAdmission),
	}
	chatCompletionMiddleware = append(chatCompletionMiddleware, servingAdmissionMiddleware...)
	chatCompletionMiddleware = append(chatCompletionMiddleware, subscriberAllowanceMiddleware...)
	if billingSvc != nil {
		chatCompletionMiddleware = append(chatCompletionMiddleware,
			middleware.WithBillingSpan(),
			middleware.WithBalanceCheck(billingSvc, billing.MinBalanceMicros, features.CustomerFunding),
			middleware.WithAPIKeySpendCap(billingSvc, features.CustomerFunding),
			middleware.WithDelegatedSpendCap(billingSvc, features.CustomerFunding),
			middleware.WithOrgMonthlySpendCap(billingSvc, features.CustomerFunding),
			middleware.WithBillingSpanEnd(),
		)
	}
	chatCompletionMiddleware = append(chatCompletionMiddleware,
		middleware.WithRouterStrategyDefault(defaultStrategy, strategyAvailability, registeredStrategies...),
		middleware.WithPolicyDebugOverride(), middleware.WithFlagOverridesHeader(authSvc),
		middleware.WithAllowedModelsOverride(services.AllowedModelsHeader, services.ParseAllowedModelsHeader),
		middleware.WithRoutingKnobsOverride(),
		middleware.WithForceEffortOverride(),
	)
	chatCompletionMiddleware = append(chatCompletionMiddleware, middleware.WithClassifierThread(services.ClassifierThreadAdmission, strategyAvailability))
	chatCompletionWithoutPolicyPin := append([]gin.HandlerFunc(nil), chatCompletionMiddleware...)
	chatCompletionMiddleware = append(chatCompletionMiddleware, policyPinMiddleware...)
	// Model-scoped delegated session tokens are supported on POST /v1/responses
	// only (wired on that route below); reject them on chat completions.
	chatCompletionMiddleware = append(chatCompletionMiddleware, middleware.RejectDelegatedSessionModelScope())
	chatCompletionGroup := engine.Group("", chatCompletionMiddleware...)
	chatCompletionGroup.POST("/v1/chat/completions", openaiapi.ChatCompletionHandler(services.ChatCompletions, authSvc, services.ErrorVocab))
	chatCompletionWithoutPolicyPinGroup := engine.Group("", chatCompletionWithoutPolicyPin...)
	chatCompletionWithoutPolicyPinGroup.POST("/v1/responses", middleware.WithDelegatedSessionModelScope(services.ParseScopedAllowedModelsHeader), openaiapi.ResponsesHandler(services.Responses, authSvc, services.ErrorVocab))
	registerGeminiRoutes(chatCompletionWithoutPolicyPinGroup, authSvc, services)

	registerClientPassthroughRoutes(engine, authSvc, services, byokRequiresOptIn, servingAdmissionMiddleware, features)

	sessionCostGroup := engine.Group("",
		middleware.WithTimeout(sessionCostTimeout),
		middleware.WithReadKey(authSvc),
		middleware.WithInstallationRateLimit(middleware.SessionCostRequestsPerMinute, time.Now),
	)
	sessionCostGroup.GET("/v1/sessions/:session_id/cost", admin.SessionCostHandler(features.TelemetryQueries))

	routeMiddleware := []gin.HandlerFunc{
		middleware.WithRouteErrorEnvelope(), middleware.WithTimeout(routeTimeout),
		middleware.WithAuth(authSvc, byokRequiresOptIn, features.ServingAdmission),
	}
	routeMiddleware = append(append(routeMiddleware, middleware.WithInstallationRouteRateLimit(features.RouteRateLimiter, features.RouteDefaultRequestsPerMinute)), servingAdmissionMiddleware...)
	routeMiddleware = append(routeMiddleware, subscriberProductScopeMiddleware...)
	if billingSvc != nil {
		routeMiddleware = append(routeMiddleware,
			middleware.WithBillingSpan(),
			middleware.WithBalanceCheck(billingSvc, billing.MinBalanceMicros, features.CustomerFunding),
			middleware.WithAPIKeySpendCap(billingSvc, features.CustomerFunding),
			middleware.WithDelegatedSpendCap(billingSvc, features.CustomerFunding),
			middleware.WithOrgMonthlySpendCap(billingSvc, features.CustomerFunding),
			middleware.WithBillingSpanEnd(),
		)
	}
	routeMiddleware = append(routeMiddleware,
		middleware.WithRouterStrategyDefault(defaultStrategy, strategyAvailability, registeredStrategies...),
		middleware.WithPolicyDebugOverride(), middleware.WithFlagOverridesHeader(authSvc),
		middleware.WithAllowedModelsOverride(services.AllowedModelsHeader, services.ParseAllowedModelsHeader),
		middleware.RejectDelegatedSessionModelScope(),
		middleware.WithRoutingKnobsOverride(),
		middleware.WithForceEffortOverride(),
	)
	routeMiddleware = append(routeMiddleware, policyPinMiddleware...)
	routeMiddleware = append(routeMiddleware, middleware.WithClassifierThread(services.ClassifierThreadAdmission, strategyAvailability))
	registerRouteDecisions(engine.Group("", routeMiddleware...), authSvc, services)
	registerRouteUsage(engine, authSvc, byokRequiresOptIn, services, features)

	previewMiddleware := []gin.HandlerFunc{
		middleware.WithTimingEntry(),
		middleware.WithTimeout(routeTimeout),
		middleware.WithAuth(authSvc, byokRequiresOptIn, features.ServingAdmission),
		middleware.WithInstallationRouteRateLimit(features.RouteRateLimiter, features.RouteDefaultRequestsPerMinute),
	}
	previewMiddleware = append(previewMiddleware, servingAdmissionMiddleware...)
	previewMiddleware = append(previewMiddleware, subscriberProductScopeMiddleware...)
	previewMiddleware = append(previewMiddleware,
		middleware.WithRouterStrategyDefault(defaultStrategy, strategyAvailability, registeredStrategies...),
		middleware.WithPolicyDebugOverride(), middleware.WithFlagOverridesHeader(authSvc),
		middleware.WithAllowedModelsOverride(services.AllowedModelsHeader, services.ParseAllowedModelsHeader),
		middleware.RejectDelegatedSessionModelScope(),
		middleware.WithRoutingKnobsOverride(),
	)
	previewMiddleware = append(previewMiddleware, policyPinMiddleware...)
	previewMiddleware = append(previewMiddleware, middleware.WithClassifierThread(services.ClassifierThreadAdmission, strategyAvailability))
	previewGroup := engine.Group("", previewMiddleware...)
	previewGroup.POST("/v1/route/preview", anthropicapi.PreviewRouteHandler(services.RoutePreviewer))

	registerAnalytics(engine, authSvc, analyticsSvc, features)

	if features.FeedbackLinks.Enabled() {
		feedbackGroup := engine.Group("/v1/feedback", middleware.WithTimeout(feedbackTimeout))
		feedbackGroup.GET("/link/:token", feedbackapi.GetContextHandler(features.FeedbackLinks))
		feedbackGroup.POST("/link", feedbackapi.SubmitHandler(features.FeedbackLinks))
		feedbackGroup.GET("/rate", feedbackapi.RateHandler(features.FeedbackLinks))
		feedbackGroup.GET("/assets/wooly-wave.png", feedbackapi.WoolyWaveHandler())
		feedbackGroup.GET("/assets/weave.svg", feedbackapi.WeaveLogoHandler())
	}
}

func registeredStrategyAvailability(catalog admin.PolicyCatalogSource) ([]router.Strategy, middleware.StrategyAvailability) {
	if catalog == nil {
		return nil, nil
	}
	return catalog.RegisteredStrategies(), catalog.PolicyStrategyAvailable
}

func registerUIStatic(engine *gin.Engine, root string) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		absRoot = root
	}
	handler := func(c *gin.Context) {
		raw := c.Param("filepath")
		raw = strings.TrimPrefix(raw, "/")

		if strings.HasSuffix(raw, "/") && raw != "" {
			target := "/ui/" + strings.TrimSuffix(raw, "/")
			c.Redirect(http.StatusPermanentRedirect, target)
			return
		}

		if raw == "" || raw == "index" {
			http.ServeFile(c.Writer, c.Request, filepath.Join(absRoot, "index.html"))
			return
		}

		cleaned := filepath.Clean("/" + raw)
		fullPath := filepath.Join(absRoot, cleaned)
		if !strings.HasPrefix(fullPath, absRoot+string(filepath.Separator)) && fullPath != absRoot {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}

		if info, statErr := os.Stat(fullPath); statErr == nil && !info.IsDir() {
			http.ServeFile(c.Writer, c.Request, fullPath)
			return
		}
		htmlPath := fullPath + ".html"
		if info, statErr := os.Stat(htmlPath); statErr == nil && !info.IsDir() {
			http.ServeFile(c.Writer, c.Request, htmlPath)
			return
		}
		c.AbortWithStatus(http.StatusNotFound)
	}
	engine.GET("/ui", handler)
	engine.HEAD("/ui", handler)
	engine.GET("/ui/*filepath", handler)
	engine.HEAD("/ui/*filepath", handler)
}

func registerStrategyDiscovery(discovery gin.IRoutes, hmmRosterSources map[router.Strategy]policy.RosterSource, features Features) {
	if features.RoutingDistribution != nil {
		discovery.GET("/v1/router/routing-distribution", middleware.WithTimeout(healthTimeout), admin.RoutingDistributionHandler(features.RoutingDistribution))
	}

	if len(hmmRosterSources) > 0 && features.RosterCatalogID != nil {
		discovery.GET("/v1/router/hmm-roster", middleware.WithTimeout(readinessTimeout), admin.HMMRosterHandler(hmmRosterSources, features.RosterCatalogID))
	}
}

func registerInstallationProviderRoutes(mgmt *gin.RouterGroup, authSvc *auth.Service, hmmModels admin.HMMRosterSource, routingCatalog admin.RoutingCatalog) {
	mgmt.GET("/excluded-providers", admin.GetExcludedProvidersHandler(authSvc, hmmModels, routingCatalog))
	mgmt.PUT("/excluded-providers", admin.UpdateExcludedProvidersHandler(authSvc, hmmModels, routingCatalog))
	mgmt.GET("/preferred-provider", admin.GetPreferredProviderHandler(authSvc, hmmModels))
	mgmt.PUT("/preferred-provider", admin.UpdatePreferredProviderHandler(authSvc, hmmModels, routingCatalog))
}

func registerInstallationModelRoutes(mgmt *gin.RouterGroup, authSvc *auth.Service, hmmModels admin.HMMRosterSource, resolveModel auth.ModelNameResolver) {
	mgmt.GET("/fast-mode-models", admin.GetFastModeModelsHandler(authSvc))
	mgmt.PUT("/fast-mode-models", admin.UpdateFastModeModelsHandler(authSvc))
	mgmt.GET("/route-decision-models", admin.GetRouteDecisionModelsHandler(authSvc))
	mgmt.PUT("/route-decision-models", admin.UpdateRouteDecisionModelsHandler(authSvc, hmmModels, resolveModel))
}
