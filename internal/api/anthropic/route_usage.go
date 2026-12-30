package anthropic

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/router"
	"weave-os/router/internal/server/middleware"
)

const HeaderRouteToken = "x-weave-route-token"

type RouteUsageRecorder interface {
	RecordRouteUsage(ctx context.Context, token string, report router.RouteUsageReport) (bool, error)
}

const stopReasonMaxTokens = "max_tokens"

type routeUsageCount string

const (
	usageInputTokens              routeUsageCount = "input_tokens"
	usageCacheReadInputTokens     routeUsageCount = "cache_read_input_tokens"
	usageCacheCreationInputTokens routeUsageCount = "cache_creation_input_tokens"
	usageOutputTokens             routeUsageCount = "output_tokens"
)

func RouteUsageHandler(svc RouteUsageRecorder) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := strings.TrimSpace(c.GetHeader(HeaderRouteToken))
		if token == "" {
			middleware.AbortRouteError(c, http.StatusBadRequest, middleware.RouteErrorInvalidRequest, "Request must include the "+HeaderRouteToken+" header.")
			return
		}
		body, ok := readRouteBody(c, func(status int, _ string, code middleware.RouteErrorCode, message string) {
			middleware.AbortRouteError(c, status, code, message)
		})
		if !ok {
			return
		}
		report, validationMessage := parseRouteUsageReport(body)
		if validationMessage != "" {
			middleware.AbortRouteError(c, http.StatusBadRequest, middleware.RouteErrorInvalidRequest, validationMessage)
			return
		}
		applied, err := svc.RecordRouteUsage(c.Request.Context(), token, report)
		if errors.Is(err, router.ErrRouteUsageTokenInvalid) {
			middleware.AbortRouteError(c, http.StatusNotFound, middleware.RouteErrorRouteNotFound, "Route token is expired, invalid, or was issued to another installation.")
			return
		}
		if err != nil {
			observability.FromGin(c).Error("Failed to record route usage", "err", err)
			middleware.AbortRouteError(c, http.StatusServiceUnavailable, middleware.RouteErrorUnavailable, "Route usage could not be recorded. Retry later.")
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"applied": applied})
	}
}

func parseRouteUsageReport(body []byte) (router.RouteUsageReport, string) {
	if !jsonpath.ValidBytes(body) || !jsonpath.ParseBytes(body).IsObject() {
		return router.RouteUsageReport{}, "Request body must be a JSON object."
	}
	model := jsonpath.GetBytes(body, "model")
	if model.Type != jsonpath.String || strings.TrimSpace(model.Str) == "" {
		return router.RouteUsageReport{}, "Request body must include model."
	}
	usage := jsonpath.GetBytes(body, "usage")
	if !usage.IsObject() {
		return router.RouteUsageReport{}, "Request body must include a usage object."
	}
	counts, stopReason, outputLimitReached, validationMessage := routeUsageCounts(body, usage)
	if validationMessage != "" {
		return router.RouteUsageReport{}, validationMessage
	}
	cacheCreation1h, validationMessage := usageCountAt(usage, "cache_creation.ephemeral_1h_input_tokens")
	if validationMessage != "" {
		return router.RouteUsageReport{}, validationMessage
	}
	inferenceGeo := ""
	if geo := usage.Get("inference_geo"); geo.Exists() && geo.Type != jsonpath.Null {
		if geo.Type != jsonpath.String {
			return router.RouteUsageReport{}, "usage.inference_geo must be a string."
		}
		switch strings.TrimSpace(geo.Str) {
		case "us", "global":
			inferenceGeo = strings.TrimSpace(geo.Str)
		}
	}
	served := jsonpath.GetBytes(body, "served_by")
	servedBy := strings.TrimSpace(served.Str)
	appliedEffort := jsonpath.GetBytes(body, "applied_effort")
	return router.RouteUsageReport{
		Model:                      strings.TrimSpace(model.Str),
		AppliedEffort:              appliedEffort.Str,
		AppliedEffortPresent:       appliedEffort.Exists(),
		StopReason:                 stopReason,
		OutputLimitReached:         outputLimitReached,
		InputTokens:                counts[usageInputTokens],
		CacheReadInputTokens:       counts[usageCacheReadInputTokens],
		CacheCreationInputTokens:   counts[usageCacheCreationInputTokens],
		CacheCreation1hInputTokens: cacheCreation1h,
		OutputTokens:               counts[usageOutputTokens],
		InferenceGeo:               inferenceGeo,
		ServedBy:                   servedBy,
		InvalidServedBy:            served.Exists() && servedBy == "",
		ResponseID:                 responsesResponseID(body, usage),
	}, ""
}

func routeUsageCounts(body []byte, usage jsonpath.Result) (map[routeUsageCount]int, string, bool, string) {
	if shape, ok := openAIUsageShapeOf(body, usage); ok {
		return openAIRouteUsageCounts(body, usage, shape)
	}
	counts := map[routeUsageCount]int{}
	for _, field := range []routeUsageCount{usageInputTokens, usageCacheReadInputTokens, usageCacheCreationInputTokens, usageOutputTokens} {
		count, validationMessage := usageCountAt(usage, string(field))
		if validationMessage != "" {
			return nil, "", false, validationMessage
		}
		counts[field] = count
	}
	stopReason := strings.TrimSpace(jsonpath.GetBytes(body, "stop_reason").String())
	return counts, stopReason, stopReason == stopReasonMaxTokens, ""
}

func usageCountAt(usage jsonpath.Result, path string) (int, string) {
	value := usage.Get(path)
	if !value.Exists() || value.Type == jsonpath.Null {
		return 0, ""
	}
	if value.Type != jsonpath.Number || value.Num < 0 || value.Num != math.Trunc(value.Num) || value.Num > math.MaxInt32 {
		return 0, "usage." + path + " must be a non-negative integer."
	}
	return int(value.Int()), ""
}
