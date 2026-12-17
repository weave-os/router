package anthropic

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/observability/logsafe"
	"weave-os/router/internal/refusal"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/armid"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type AnthropicRouter interface {
	RouteAnthropicRequest(ctx context.Context, body []byte, headers http.Header) (router.RouteResult, error)
}

type OpenAIRouter interface {
	RouteOpenAIRequest(ctx context.Context, endpoint router.TranslationEndpoint, body []byte, headers http.Header) (router.RouteResult, error)
}

type GeminiRouter interface {
	RouteGeminiRequest(ctx context.Context, endpoint router.TranslationEndpoint, body []byte, headers http.Header) (router.RouteResult, error)
}

type routeFunc func(ctx context.Context, body []byte, headers http.Header) (router.RouteResult, error)

type routeInputShape struct {
	conversationPath               string
	conversationName               string
	reasoningOffPath               string
	reasoningOff                   string
	reasoningDisabledFn            func(body []byte) bool
	writeError                     func(c *gin.Context, status int, errType, message string)
	refusalErrorType               func(refusal.Contract) string
	fullFormatRequiresConversation bool
}

var (
	anthropicRouteInput = routeInputShape{conversationPath: "messages", conversationName: "message", reasoningOffPath: "thinking.type", reasoningOff: string(router.RouteThinkingDisabled), writeError: writeAnthropicError, refusalErrorType: refusal.Contract.AnthropicType}
	openAIRouteInputs   = map[router.TranslationEndpoint]routeInputShape{
		router.EndpointOpenAIChat:      {conversationPath: "messages", conversationName: "message", reasoningOffPath: "reasoning_effort", reasoningOff: "none", writeError: writeOpenAIRouteError, refusalErrorType: refusal.Contract.OpenAIType, fullFormatRequiresConversation: true},
		router.EndpointOpenAIResponses: {conversationPath: "input", conversationName: "input item", reasoningOffPath: "reasoning.effort", reasoningOff: "none", writeError: writeOpenAIRouteError, refusalErrorType: refusal.Contract.OpenAIType, fullFormatRequiresConversation: true},
	}
	geminiRouteInput = routeInputShape{conversationPath: "contents", conversationName: "content", reasoningDisabledFn: geminiThinkingDisabled, writeError: writeGeminiRouteError, refusalErrorType: refusal.Contract.GeminiStatus, fullFormatRequiresConversation: true}
)

func (shape routeInputShape) hasConversation(body []byte) bool {
	conversation := gjson.GetBytes(body, shape.conversationPath)
	if conversation.Type == gjson.String {
		return shape.conversationPath == "input" && conversation.Str != ""
	}
	return conversation.IsArray() && conversation.Get("0").Exists()
}

func (shape routeInputShape) reasoningDisabled(body []byte) bool {
	if shape.reasoningDisabledFn != nil {
		return shape.reasoningDisabledFn(body)
	}
	return gjson.GetBytes(body, shape.reasoningOffPath).String() == shape.reasoningOff
}

func geminiThinkingDisabled(body []byte) bool {
	thinking := gjson.GetBytes(body, "generationConfig.thinkingConfig")
	if level := thinking.Get("thinkingLevel"); level.Exists() {
		return gjsonResultDisabled(level)
	}
	if budget := thinking.Get("thinkingBudget"); budget.Exists() && budget.Type == gjson.Number {
		return budget.Int() == 0
	}
	return false
}

func gjsonResultDisabled(value gjson.Result) bool {
	if value.Type != gjson.String {
		return value.Type == gjson.Null
	}
	switch strings.ToLower(strings.TrimSpace(value.String())) {
	case "", "none", "disabled":
		return true
	default:
		return false
	}
}

type CompactModelNamer func(routeDecisionAliases map[string]string, gatewayModelAliases map[string]map[string]string, provider, model string) string

func RouteHandler(svc AnthropicRouter, authSvc *auth.Service, compactModelName CompactModelNamer) gin.HandlerFunc {
	route := func(ctx context.Context, body []byte, headers http.Header) (router.RouteResult, error) {
		return svc.RouteAnthropicRequest(ctx, body, headers)
	}
	return routeHandler(route, anthropicRouteInput, authSvc, compactModelName)
}

func OpenAIRouteHandler(svc OpenAIRouter, endpoint router.TranslationEndpoint, authSvc *auth.Service, compactModelName CompactModelNamer) gin.HandlerFunc {
	shape := openAIRouteInputs[endpoint]
	route := func(ctx context.Context, body []byte, headers http.Header) (router.RouteResult, error) {
		return svc.RouteOpenAIRequest(ctx, endpoint, body, headers)
	}
	return routeHandler(route, shape, authSvc, compactModelName)
}

func GeminiRouteHandler(svc GeminiRouter, authSvc *auth.Service, compactModelName CompactModelNamer) gin.HandlerFunc {
	route := func(ctx context.Context, body []byte, headers http.Header) (router.RouteResult, error) {
		return svc.RouteGeminiRequest(ctx, router.EndpointGeminiGenerate, body, headers)
	}
	return routeHandler(route, geminiRouteInput, authSvc, compactModelName)
}

func routeHandler(route routeFunc, shape routeInputShape, authSvc *auth.Service, compactModelName CompactModelNamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		compact := flags.RouteDecisionFormatFrom(c.Request.Context()) == flags.RouteDecisionFormatCompact
		fail := func(status int, errType string, code middleware.RouteErrorCode, message string) {
			if compact {
				middleware.AbortRouteError(c, status, code, message)
				return
			}
			shape.writeError(c, status, errType, message)
		}

		body, ok := readRouteBody(c, fail)
		if !ok || compact && !compactRouteInputValid(c, shape, body) {
			return
		}
		if !compact && shape.fullFormatRequiresConversation && !shape.hasConversation(body) {
			fail(http.StatusBadRequest, "invalid_request_error", middleware.RouteErrorInvalidRequest, "Request body must include at least one "+shape.conversationName+".")
			return
		}

		body, err := withoutUpstreamGatewayEndUser(c.Request.Context(), body)
		if err != nil {
			fail(http.StatusBadRequest, "invalid_request_error", middleware.RouteErrorInvalidRequest, "Request body must be a JSON object.")
			return
		}
		ctx := stashClientIdentity(c.Request.Context(), c.Request.Header, body)
		ctx = auth.ResolveUserIdentityFromContext(ctx, authSvc, middleware.InstallationFrom(c), middleware.APIKeyFrom(c), requestcontext.CallerFrom(ctx))
		c.Request = c.Request.WithContext(ctx)
		decision, routeErr := route(ctx, body, c.Request.Header)
		if routeErr != nil {
			writeRouteFailure(c, compact, shape, fail, routeErr)
			return
		}

		if compact {
			writeCompactRouteDecision(c, shape.reasoningDisabled(body), decision, compactModelName)
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"model":    decision.Model,
			"effort":   decision.Effort,
			"provider": decision.Provider,
			"reason":   decision.Reason,
		})
	}
}

func writeRouteFailure(c *gin.Context, compact bool, shape routeInputShape, fail func(status int, errType string, code middleware.RouteErrorCode, message string), routeErr error) {
	log := observability.FromGin(c)
	switch {
	case errors.Is(routeErr, ingress.ErrRequestNotJSONObject):
		fail(http.StatusBadRequest, "invalid_request_error", middleware.RouteErrorInvalidRequest, "Request body must be a JSON object.")
	case errors.Is(routeErr, router.ErrRouteInputInvalid):
		log.Debug("Invalid route input", "err", routeErr)
		fail(http.StatusBadRequest, "invalid_request_error", middleware.RouteErrorInvalidRequest, "Request body is not a valid request for this route.")
	case errors.Is(routeErr, router.ErrInvalidRoutingKnobs):
		log.Warn("Invalid routing knobs supplied on route", "err", routeErr)
		fail(http.StatusBadRequest, "invalid_request_error", middleware.RouteErrorInvalidRequest, "Invalid routing knobs supplied.")
	case errors.Is(routeErr, router.ErrPolicyPinUnavailable):
		log.Warn("Policy pin unavailable on route", "err", routeErr)
		fail(http.StatusServiceUnavailable, "api_error", middleware.RouteErrorNoDecision, router.PolicyPinUnavailableReason)
	case errors.Is(routeErr, router.ErrTranslationProviderUnavailable):
		log.Warn("No compatible Gemini provider available on route", "err", routeErr)
		c.Header("Retry-After", "1")
		fail(http.StatusServiceUnavailable, "api_error", middleware.RouteErrorNoDecision, "No compatible provider is currently available for this request.")
	case errors.Is(routeErr, credentials.ErrWeaveCreditsDisabled):
		log.Warn("Route refused: Weave credits disabled and no customer funding source", "err", routeErr)
		contract := refusal.WeaveCreditsDisabled.Contract()
		middleware.SetRefusalHeaders(c, contract)
		fail(contract.Status, shape.refusalErrorType(contract), middleware.RouteErrorCode(contract.Code), contract.Message)
	case compact:
		log.Error("Routing failed", "err", routeErr)
		middleware.AbortRouteError(c, http.StatusServiceUnavailable, middleware.RouteErrorNoDecision, "Routing failed.")
	default:
		log.Error("Routing failed", "err", routeErr)
		shape.writeError(c, http.StatusBadGateway, "api_error", "Routing failed.")
	}
}

func writeOpenAIRouteError(c *gin.Context, status int, errType, message string) {
	c.AbortWithStatusJSON(status, gin.H{
		"error": gin.H{
			"message": message,
			"type":    errType,
			"param":   nil,
			"code":    nil,
		},
	})
}

func writeGeminiRouteError(c *gin.Context, status int, _, message string) {
	c.AbortWithStatusJSON(status, gin.H{
		"error": gin.H{
			"code":    status,
			"message": message,
			"status":  geminiRouteErrorStatus(status),
		},
	})
}

func geminiRouteErrorStatus(status int) string {
	if status == http.StatusRequestEntityTooLarge {
		return "INVALID_ARGUMENT"
	}
	if status == http.StatusBadGateway {
		return "UPSTREAM_ERROR"
	}
	return refusal.Contract{Status: status}.GeminiStatus()
}

func readRouteBody(c *gin.Context, fail func(status int, errType string, code middleware.RouteErrorCode, message string)) ([]byte, bool) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, requestcontext.MaxRequestBodyBytes+1))
	if err != nil {
		observability.FromGin(c).Debug("Failed to read request body", "err", err)
		fail(http.StatusBadRequest, "invalid_request_error", middleware.RouteErrorInvalidRequest, "Failed to read request body.")
		return nil, false
	}
	if len(body) > requestcontext.MaxRequestBodyBytes {
		logOversizeBody(observability.FromGin(c), c.Request)
		fail(http.StatusRequestEntityTooLarge, "invalid_request_error", middleware.RouteErrorInvalidRequest, "Request body too large.")
		return nil, false
	}
	return body, true
}

func compactRouteInputValid(c *gin.Context, shape routeInputShape, body []byte) bool {
	model := gjson.GetBytes(body, "model").String()
	switch {
	case !gjson.ValidBytes(body):
		middleware.AbortRouteError(c, http.StatusBadRequest, middleware.RouteErrorInvalidRequest, "Request body must be a JSON object.")
	case model == "":
		middleware.AbortRouteError(c, http.StatusBadRequest, middleware.RouteErrorInvalidRequest, "Request body must include model.")
	case !shape.hasConversation(body):
		middleware.AbortRouteError(c, http.StatusBadRequest, middleware.RouteErrorInvalidRequest, "Request body must include at least one "+shape.conversationName+".")
	case model != router.ModelAutomaticAlias && !router.IsRoutingModel(model):
		observability.FromGin(c).Debug("Concrete model refused on compact route", "model", model)
		middleware.AbortRouteError(c, http.StatusForbidden, middleware.RouteErrorRoutingModelNotPermitted, "Only weave-* routing models can be routed.")
	default:
		return true
	}
	return false
}

func writeCompactRouteDecision(c *gin.Context, thinkingOff bool, result router.RouteResult, compactModelName CompactModelNamer) {
	aliases := requestcontext.RouteDecisionModelAliasesFromContext(c.Request.Context())
	model, armEffort := armid.SplitEffort(result.Model)
	if !slices.Contains(result.DecisionModels, model) {
		observability.FromGin(c).Warn("Routed model is outside the route decision models", "model", result.Model)
		middleware.AbortRouteError(c, http.StatusServiceUnavailable, middleware.RouteErrorNoDecision, "No route decision model is available for this request.")
		return
	}
	if result.UsageToken != "" {
		c.Header(HeaderRouteToken, result.UsageToken)
	}
	caps := router.Lookup(model)
	thinking, effort := router.RouteThinkingOff(caps, thinkingOff, cmp.Or(result.Effort, armEffort))
	compactDecision := gin.H{"model": compactModelName(aliases, credentials.GatewayModelAliasMaps(credentials.ExternalKeysFromContext(c.Request.Context())), result.Provider, model)}
	if router.IsValidEffort(effort) {
		compactDecision["effort"] = router.CanonicalizeEffort(effort)
	}
	if thinking != router.RouteThinkingDefault {
		compactDecision["thinking"] = gin.H{"type": string(thinking)}
	}
	c.JSON(http.StatusOK, compactDecision)
}

type RoutePreviewer interface {
	PreviewAnthropicRoute(ctx context.Context, body []byte, headers http.Header) (policy.PreviewResult, error)
}

func PreviewRouteHandler(svc RoutePreviewer) gin.HandlerFunc {
	return func(c *gin.Context) {
		log := observability.FromGin(c)
		installation := middleware.InstallationFrom(c)
		if installation == nil || !installation.PolicyHeaderOverridesEnabled {
			writeAnthropicError(c, http.StatusForbidden, "permission_error", "Route preview isn't enabled for this installation.")
			return
		}
		strategy := router.StrategyFromContext(c.Request.Context())
		if !router.IsStableHMMStrategy(strategy) {
			writeAnthropicError(c, http.StatusBadRequest, "invalid_request_error", "Route preview requires an HMM strategy.")
			return
		}

		body, err := io.ReadAll(io.LimitReader(c.Request.Body, requestcontext.MaxRequestBodyBytes+1))
		if err != nil {
			log.Debug("Failed to read route preview body", "err", err)
			writeAnthropicError(c, http.StatusBadRequest, "invalid_request_error", "Failed to read request body.")
			return
		}
		if len(body) > requestcontext.MaxRequestBodyBytes {
			logOversizeBody(log, c.Request)
			writeAnthropicError(c, http.StatusRequestEntityTooLarge, "invalid_request_error", "Request body too large.")
			return
		}

		result, previewErr := svc.PreviewAnthropicRoute(c.Request.Context(), body, c.Request.Header)
		if previewErr != nil {
			if errors.Is(previewErr, ingress.ErrRequestNotJSONObject) {
				writeAnthropicError(c, http.StatusBadRequest, "invalid_request_error", "Request body must be a JSON object.")
				return
			}
			if errors.Is(previewErr, router.ErrInvalidRoutingKnobs) {
				writeAnthropicError(c, http.StatusBadRequest, "invalid_request_error", "Invalid routing knobs supplied.")
				return
			}
			if errors.Is(previewErr, credentials.ErrWeaveCreditsDisabled) {
				log.Warn("Route preview refused: Weave credits disabled and no customer funding source", "err", logsafe.Error(previewErr))
				contract := refusal.WeaveCreditsDisabled.Contract()
				middleware.SetRefusalHeaders(c, contract)
				writeAnthropicError(c, contract.Status, contract.AnthropicType(), contract.Message)
				return
			}
			if errors.Is(previewErr, router.ErrPolicyPinUnavailable) {
				log.Warn("Policy pin unavailable on route preview", "err", logsafe.Error(previewErr))
				writeAnthropicError(c, http.StatusServiceUnavailable, "api_error", router.PolicyPinUnavailableReason)
				return
			}
			log.Error("Route preview failed", "err", logsafe.Error(previewErr))
			writeAnthropicError(c, http.StatusBadGateway, "api_error", "Route preview failed.")
			return
		}
		c.JSON(http.StatusOK, result)
	}
}
