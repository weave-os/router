package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"weave-os/router/internal/httpbody"
	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/timing"

	"github.com/gin-gonic/gin"
)

const classifierThreadField = "weave_classifier_thread"

type ClassifierThreadAdmission interface {
	AdmitClassifierThread(ctx context.Context, threadToken string) (context.Context, error)
}

var classifierThreadDecisionOnlyPaths = []string{"/v1/route", "/v1/route/chat/completions", "/v1/route/responses", "/v1/route/preview", "/v1/route/handoff"}

func WithClassifierThread(service ClassifierThreadAdmission, availability StrategyAvailability) gin.HandlerFunc {
	return func(c *gin.Context) {
		threadToken := c.GetHeader(requestcontext.ClassifierThreadHeader)
		headerValues := c.Request.Header.Values(requestcontext.ClassifierThreadHeader)
		c.Request.Header.Del(requestcontext.ClassifierThreadHeader)
		if len(headerValues) == 1 && threadToken == requestcontext.ClassifierThreadUnavailableToken {
			observability.FromGin(c).Warn("Client could not enroll classifier thread", "path", c.FullPath())
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "classifier_client_unavailable"})
			return
		}
		if len(headerValues) > 1 || (len(headerValues) == 1 && threadToken == "") {
			observability.FromGin(c).Debug("Invalid classifier thread header", "path", c.FullPath(), "header_count", len(headerValues))
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": "invalid_classifier_thread"})
			return
		}
		body, err := httpbody.Read(c.Request.Context(), c.Request.Body)
		if err != nil || len(body) > requestcontext.MaxRequestBodyBytes {
			observability.FromGin(c).Debug("Classifier request body read rejected", "path", c.FullPath(), "size_bytes", len(body), "max_body_bytes", requestcontext.MaxRequestBodyBytes, "err", err)
			status := http.StatusBadRequest
			if len(body) > requestcontext.MaxRequestBodyBytes {
				status = http.StatusRequestEntityTooLarge
			}
			c.AbortWithStatusJSON(status, gin.H{"error": "invalid_request_body"})
			return
		}
		stage := timing.PathFrom(c.Request.Context()).Start(timing.Admission)
		defer stage.End()
		if jsonpath.GetBytes(body, classifierThreadField).Exists() {
			var fields map[string]json.RawMessage
			var bodyToken string
			if json.Unmarshal(body, &fields) != nil || json.Unmarshal(fields[classifierThreadField], &bodyToken) != nil || bodyToken == "" || (threadToken != "" && threadToken != bodyToken) {
				observability.FromGin(c).Debug("Invalid classifier body token or conflicting header", "path", c.FullPath())
				c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": "invalid_classifier_thread"})
				return
			}
			threadToken = bodyToken
			delete(fields, classifierThreadField)
			body, err = json.Marshal(fields)
			if err != nil {
				observability.FromGin(c).Error("Failed to remove classifier token from request", "path", c.FullPath(), "err", err)
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid_request_body"})
				return
			}
		}
		c.Request.Body = httpbody.Buffered(body)
		c.Request.ContentLength = int64(len(body))
		if threadToken != "" && slices.Contains(classifierThreadDecisionOnlyPaths, c.FullPath()) {
			observability.FromGin(c).Debug("Classifier thread requires an inference endpoint", "path", c.FullPath())
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": "classifier_requires_inference_endpoint"})
			return
		}
		ctx, err := service.AdmitClassifierThread(c.Request.Context(), threadToken)
		if err != nil {
			observability.FromGin(c).Warn("Classifier thread admission rejected", "path", c.FullPath(), "err", err)
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": "classifier_thread_unavailable"})
			return
		}
		c.Request = c.Request.WithContext(ctx)
		if !applyRoutingModel(c, body, availability) {
			return
		}
		stage.End()
		c.Next()
	}
}
