package middleware

import (
	"weave-os/router/internal/auth"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/timing"

	"github.com/gin-gonic/gin"
)

func WithCallerSubscriber(svc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		stage := timing.PathFrom(c.Request.Context()).Start(timing.Billing)
		defer stage.End()
		apiKey := APIKeyFrom(c)
		if apiKey == nil {
			stage.End()
			c.Next()
			return
		}
		if _, internalTest := requestcontext.InternalTestIdentityFrom(c.Request.Context()); internalTest {
			stage.End()
			c.Next()
			return
		}
		subscriberID, err := svc.AllowanceSubscriberForRequest(c.Request.Context(), apiKey, requestcontext.ClientIdentityFromHeaders(c.Request.Header).Email)
		if err != nil {
			observability.FromGin(c).Error("Failed to resolve the caller's subscriber; refusing request", "api_key_id", apiKey.ID, "err", err)
			abortBillingUnavailable(c)
			return
		}
		c.Set(ctxKeyCallerSubscriber, subscriberID)
		stage.End()
		c.Next()
	}
}
