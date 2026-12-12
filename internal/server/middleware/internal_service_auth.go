package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/internalauth"
	"weave-os/router/internal/refusal"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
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

func RequireInternalSubscriptionScope(svc *auth.Service) gin.HandlerFunc {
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
		subscriberID := strings.TrimSpace(c.Param("subscriberID"))
		if _, err := uuid.Parse(subscriberID); err != nil {
			rejectInternalScope(c)
			return
		}
		if caller.Scope.SubscriberID != "" && !caller.Scope.AllowsSubscriber(subscriberID) {
			rejectInternalScope(c)
			return
		}
		if caller.Scope.InstallationID == "" && caller.Scope.SubscriberID == "" {
			rejectInternalScope(c)
			return
		}
		if caller.Scope.InstallationID != "" {
			if _, err := svc.SubscriberEnrollmentOwner(c.Request.Context(), subscriberID); err != nil {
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
		const maxBodyBytes = 1 << 20
		body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxBodyBytes+1))
		if err != nil || len(body) > maxBodyBytes {
			return ""
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		return internalJSONField(body, field.Key)
	default:
		return ""
	}
}

func internalJSONField(body []byte, key string) string {
	decoder := json.NewDecoder(bytes.NewReader(body))
	opening, err := decoder.Token()
	if err != nil || opening != json.Delim('{') {
		return ""
	}
	raw, found := scanInternalJSONMembers(decoder, key)
	if !found {
		return ""
	}
	closing, err := decoder.Token()
	if err != nil || closing != json.Delim('}') {
		return ""
	}
	if _, err := decoder.Token(); err != io.EOF {
		return ""
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return strings.TrimSpace(value)
}

func scanInternalJSONMembers(decoder *json.Decoder, key string) (json.RawMessage, bool) {
	var raw json.RawMessage
	var matched bool
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, false
		}
		fieldKey, ok := token.(string)
		if !ok {
			return nil, false
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return nil, false
		}
		if !strings.EqualFold(fieldKey, key) {
			continue
		}
		if matched {
			return nil, false
		}
		raw, matched = value, true
	}
	return raw, matched
}
