package middleware

import (
	"weave-os/router/internal/auth"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/requestcontext"

	"github.com/gin-gonic/gin"
)

func WithCallerSubscriber(svc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		apiKey := APIKeyFrom(c)
		if apiKey == nil {
			c.Next()
			return
		}
		if internalTestRequest(c) {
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
		if apiKey.CredentialSubjectID == "" {
			c.Request = c.Request.WithContext(requestcontext.WithAllowanceSubscriber(c.Request.Context(), apiKey.InstallationID, subscriberID))
		}
		c.Next()
	}
}

func internalTestRequest(c *gin.Context) bool {
	if _, internalTest := requestcontext.InternalTestIdentityFrom(c.Request.Context()); internalTest {
		return true
	}
	assertion := policyregistry.ServingAssertionFromContext(c.Request.Context())
	return assertion != nil && assertion.TestPlan != nil
}
