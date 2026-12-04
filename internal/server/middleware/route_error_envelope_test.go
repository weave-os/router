package middleware_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/server/middleware"
)

func routeEnvelopeEngine(format flags.RouteDecisionFormat, handler gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.POST("/v1/route", middleware.WithRouteErrorEnvelope(), func(c *gin.Context) {
		overrides := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(format)}}
		c.Request = c.Request.WithContext(flags.WithOverrides(c.Request.Context(), overrides))
		c.Next()
	}, handler)
	return engine
}

func serveRoute(t *testing.T, engine *gin.Engine) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", nil))
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	return rec, got
}

func TestRouteErrorEnvelope_CompactRewritesFlatRefusal(t *testing.T) {
	engine := routeEnvelopeEngine(flags.RouteDecisionFormatCompact, func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusMisdirectedRequest, gin.H{"error": "misdirected_serving_channel", "message": "beta only", "base_url": "https://beta.example.test"})
	})

	rec, got := serveRoute(t, engine)

	require.Equal(t, http.StatusMisdirectedRequest, rec.Code)
	assert.Equal(t, map[string]any{"error": map[string]any{
		"code": "misdirected_serving_channel", "message": "beta only", "beta_url": "https://beta.example.test",
	}}, got)
}

func TestRouteErrorEnvelope_CompactRewritesNestedRefusal(t *testing.T) {
	engine := routeEnvelopeEngine(flags.RouteDecisionFormatCompact, func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"type": "error", "error": gin.H{"type": "permission_error", "code": "routing_model_not_permitted", "message": "nope"}})
	})

	rec, got := serveRoute(t, engine)

	require.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, map[string]any{"error": map[string]any{"code": "routing_model_not_permitted", "message": "nope"}}, got)
}

func TestRouteErrorEnvelope_CompactFillsMissingCodeAndMessage(t *testing.T) {
	engine := routeEnvelopeEngine(flags.RouteDecisionFormatCompact, func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{})
	})

	rec, got := serveRoute(t, engine)

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, map[string]any{"error": map[string]any{"code": "no_decision", "message": "Service Unavailable"}}, got)
}

func TestRouteErrorEnvelope_CompactLeavesSuccessAlone(t *testing.T) {
	engine := routeEnvelopeEngine(flags.RouteDecisionFormatCompact, func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"model": "m"})
	})

	rec, got := serveRoute(t, engine)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, map[string]any{"model": "m"}, got)
}

func TestRouteErrorEnvelope_FullFormatLeavesErrorsAlone(t *testing.T) {
	engine := routeEnvelopeEngine(flags.RouteDecisionFormatFull, func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": "start_new_thread_to_change_router"})
	})

	rec, got := serveRoute(t, engine)

	require.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, map[string]any{"error": "start_new_thread_to_change_router"}, got)
}

func TestRouteErrorEnvelope_FullFormatAddsCodeToAnthropicErrors(t *testing.T) {
	engine := routeEnvelopeEngine(flags.RouteDecisionFormatFull, func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusBadGateway, gin.H{"type": "error", "error": gin.H{"type": "api_error", "message": "Routing failed."}})
	})

	rec, got := serveRoute(t, engine)

	require.Equal(t, http.StatusBadGateway, rec.Code)
	assert.Equal(t, map[string]any{"type": "error", "error": map[string]any{"type": "api_error", "code": "api_error", "message": "Routing failed."}}, got)
}

func TestRouteErrorEnvelope_FullFormatKeepsAnExistingCode(t *testing.T) {
	engine := routeEnvelopeEngine(flags.RouteDecisionFormatFull, func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"type": "error", "error": gin.H{"type": "authentication_error", "code": "invalid_api_key", "message": "Invalid API key."}})
	})

	rec, got := serveRoute(t, engine)

	require.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Equal(t, map[string]any{"type": "error", "error": map[string]any{"type": "authentication_error", "code": "invalid_api_key", "message": "Invalid API key."}}, got)
}

func TestRouteErrorEnvelope_UnsetFormatIsFull(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.POST("/v1/route", middleware.WithRouteErrorEnvelope(), func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusMisdirectedRequest, gin.H{"error": "misdirected_serving_channel", "base_url": "https://beta.example"})
	})

	rec, got := serveRoute(t, engine)

	require.Equal(t, http.StatusMisdirectedRequest, rec.Code)
	assert.Equal(t, map[string]any{"error": "misdirected_serving_channel", "base_url": "https://beta.example"}, got)
}

func TestRouteErrorEnvelope_PanicStillReturns500(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(gin.Recovery())
	engine.POST("/v1/route", middleware.WithRouteErrorEnvelope(), func(*gin.Context) {
		panic("route handler failed")
	})
	rec := httptest.NewRecorder()

	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", nil))

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestRouteErrorEnvelope_InvalidKeyUsesTheContractCode(t *testing.T) {
	for _, format := range []flags.RouteDecisionFormat{flags.RouteDecisionFormatFull, flags.RouteDecisionFormatCompact} {
		t.Run(string(format), func(t *testing.T) {
			engine := routeEnvelopeEngine(format, func(c *gin.Context) {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"type": "error", "error": gin.H{"type": "authentication_error", "code": "invalid_key", "message": "Invalid or missing Router API key."}})
			})

			rec, got := serveRoute(t, engine)

			require.Equal(t, http.StatusUnauthorized, rec.Code)
			errorBody, ok := got["error"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, "invalid_api_key", errorBody["code"])
		})
	}
}

func TestRouteErrorEnvelope_UnauthenticatedRefusalUsesTheContractCode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.POST("/v1/route", middleware.WithRouteErrorEnvelope(), func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"type": "error", "error": gin.H{"type": "authentication_error", "code": "invalid_key", "message": "Invalid or missing Router API key."}})
	})

	rec, got := serveRoute(t, engine)

	require.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Equal(t, map[string]any{"type": "error", "error": map[string]any{"type": "authentication_error", "code": "invalid_api_key", "message": "Invalid or missing Router API key."}}, got)
}

func TestRouteErrorEnvelope_CompactClientErrorsUseTheContractCode(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   gin.H
	}{
		{http.StatusBadRequest, gin.H{"error": "invalid_request_body"}},
		{http.StatusRequestEntityTooLarge, gin.H{"error": "request_body_too_large"}},
		{http.StatusBadRequest, gin.H{"error": "unknown_routing_model"}},
	} {
		engine := routeEnvelopeEngine(flags.RouteDecisionFormatCompact, func(c *gin.Context) {
			c.AbortWithStatusJSON(tc.status, tc.body)
		})

		rec, got := serveRoute(t, engine)

		require.Equal(t, tc.status, rec.Code)
		assert.Equal(t, map[string]any{"error": map[string]any{"code": "invalid_request", "message": http.StatusText(tc.status)}}, got)
	}
}

func TestRouteErrorEnvelope_FullFormatKeepsClientErrorCodes(t *testing.T) {
	engine := routeEnvelopeEngine(flags.RouteDecisionFormatFull, func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request_body_too_large"})
	})

	rec, got := serveRoute(t, engine)

	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	assert.Equal(t, map[string]any{"error": "request_body_too_large"}, got)
}
