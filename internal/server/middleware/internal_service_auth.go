package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"

	"weave-os/router/internal/internalauth"
	"weave-os/router/internal/refusal"

	"github.com/gin-gonic/gin"
)

const internalServiceTokenHeader = "X-Weave-Internal-Token"

func WithInternalServiceAuth(cfg internalauth.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		presented := strings.TrimSpace(c.GetHeader(internalServiceTokenHeader))
		caller, ok := cfg.Authenticate(presented)
		if !ok {
			abortRefusal(c, refusal.InvalidKey, nil)
			return
		}
		c.Request = c.Request.WithContext(internalauth.WithCaller(c.Request.Context(), caller))
		c.Next()
	}
}

func RequireInternalAdmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		caller, ok := internalCaller(c)
		if !ok || !caller.Scope.Admin {
			rejectInternalScope(c)
			return
		}
		c.Next()
	}
}

func RequireInternalTenant(fields ...internalauth.Field) gin.HandlerFunc {
	return func(c *gin.Context) {
		caller, ok := internalCaller(c)
		if !ok {
			rejectInternalScope(c)
			return
		}
		if caller.Scope.Admin {
			c.Next()
			return
		}
		for _, field := range fields {
			value := internalFieldValue(c, field)
			if value == "" {
				rejectInternalScope(c)
				return
			}
			allowed := false
			switch field.Name {
			case "installation_id":
				allowed = caller.Scope.AllowsInstallation(value)
			case "subscriber_id":
				allowed = caller.Scope.AllowsSubscriber(value)
			case "organization_id":
				allowed = caller.Scope.AllowsOrganization(value)
			}
			if !allowed {
				rejectInternalScope(c)
				return
			}
		}
		c.Next()
	}
}

func internalCaller(c *gin.Context) (internalauth.Caller, bool) {
	if caller, ok := internalauth.CallerFromContext(c.Request.Context()); ok {
		return caller, true
	}
	return internalauth.Caller{}, false
}

func rejectInternalScope(c *gin.Context) {
	abortRefusal(c, refusal.InternalTenantScopeRejected, nil)
}

func internalFieldValue(c *gin.Context, field internalauth.Field) string {
	switch field.Source {
	case internalauth.FieldParam:
		return strings.TrimSpace(c.Param(field.Key))
	case internalauth.FieldQuery:
		return strings.TrimSpace(c.Query(field.Key))
	case internalauth.FieldJSON:
		if c.Request.Body == nil {
			return ""
		}
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			return ""
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		var values map[string]json.RawMessage
		if json.Unmarshal(body, &values) != nil {
			return ""
		}
		raw, exists := values[field.Key]
		if !exists {
			return ""
		}
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return ""
		}
		return strings.TrimSpace(value)
	default:
		return ""
	}
}
