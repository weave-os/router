package anthropic

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/observability"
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

type CompactModelNamer func(routeDecisionAliases map[string]string, gatewayModelAliases map[string]map[string]string, provider, model string) string

func RouteHandler(svc AnthropicRouter, authSvc *auth.Service, compactModelName CompactModelNamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		log := observability.FromGin(c)
		compact := flags.RouteDecisionFormatFrom(c.Request.Context()) == flags.RouteDecisionFormatCompact
		fail := func(status int, errType string, code middleware.RouteErrorCode, message string) {
			if compact {
				middleware.AbortRouteError(c, status, code, message)
				return
			}
			writeAnthropicError(c, status, errType, message)
		}

		body, ok := readRouteBody(c, fail)
		if !ok || compact && !compactRouteInputValid(c, body) {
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
		decision, routeErr := svc.RouteAnthropicRequest(ctx, body, c.Request.Header)
		if routeErr != nil {
			if errors.Is(routeErr, ingress.ErrRequestNotJSONObject) {
				fail(http.StatusBadRequest, "invalid_request_error", middleware.RouteErrorInvalidRequest, "Request body must be a JSON object.")
				return
			}
			if errors.Is(routeErr, router.ErrInvalidRoutingKnobs) {
				log.Warn("Invalid routing knobs supplied on route", "err", routeErr)
				fail(http.StatusBadRequest, "invalid_request_error", middleware.RouteErrorInvalidRequest, "Invalid routing knobs supplied.")
				return
			}
			if errors.Is(routeErr, router.ErrPolicyPinUnavailable) {
				log.Warn("Policy pin unavailable on route", "err", routeErr)
				fail(http.StatusServiceUnavailable, "api_error", middleware.RouteErrorNoDecision, router.PolicyPinUnavailableReason)
				return
			}
			log.Error("Routing failed", "err", routeErr)
			if compact {
				middleware.AbortRouteError(c, http.StatusServiceUnavailable, middleware.RouteErrorNoDecision, "Routing failed.")
				return
			}
			writeAnthropicError(c, http.StatusBadGateway, "api_error", "Routing failed.")
			return
		}

		if compact {
			writeCompactRouteDecision(c, body, decision, compactModelName)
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

func compactRouteInputValid(c *gin.Context, body []byte) bool {
	model := gjson.GetBytes(body, "model").String()
	messages := gjson.GetBytes(body, "messages")
	switch {
	case !gjson.ValidBytes(body):
		middleware.AbortRouteError(c, http.StatusBadRequest, middleware.RouteErrorInvalidRequest, "Request body must be a JSON object.")
	case model == "":
		middleware.AbortRouteError(c, http.StatusBadRequest, middleware.RouteErrorInvalidRequest, "Request body must include model.")
	case !messages.IsArray() || !messages.Get("0").Exists():
		middleware.AbortRouteError(c, http.StatusBadRequest, middleware.RouteErrorInvalidRequest, "Request body must include at least one message.")
	case !router.IsRoutingModel(model):
		observability.FromGin(c).Debug("Concrete model refused on compact route", "model", model)
		middleware.AbortRouteError(c, http.StatusForbidden, middleware.RouteErrorRoutingModelNotPermitted, "Only weave-* routing models can be routed.")
	default:
		return true
	}
	return false
}

func writeCompactRouteDecision(c *gin.Context, body []byte, result router.RouteResult, compactModelName CompactModelNamer) {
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
	thinkingOff := gjson.GetBytes(body, "thinking.type").String() == string(router.RouteThinkingDisabled)
	thinking, effort := router.RouteThinkingOff(caps, thinkingOff, cmp.Or(result.Effort, armEffort))
	if len(caps.Reasoning().Levels) == 0 {
		effort = ""
	}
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
			if errors.Is(previewErr, router.ErrPolicyPinUnavailable) {
				log.Warn("Policy pin unavailable on route preview", "err", previewErr)
				writeAnthropicError(c, http.StatusServiceUnavailable, "api_error", router.PolicyPinUnavailableReason)
				return
			}
			log.Error("Route preview failed", "err", previewErr)
			writeAnthropicError(c, http.StatusBadGateway, "api_error", "Route preview failed.")
			return
		}
		c.JSON(http.StatusOK, result)
	}
}
