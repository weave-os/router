package middleware

import (
	"weave-os/router/internal/auth"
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
		if _, internalTest := requestcontext.InternalTestIdentityFrom(c.Request.Context()); internalTest {
			c.Next()
			return
		}
		subscriberID := apiKey.CredentialSubjectID
		c.Set(ctxKeyCallerSubscriber, subscriberID)
		c.Next()
	}
}
