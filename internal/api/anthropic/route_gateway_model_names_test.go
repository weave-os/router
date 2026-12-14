package anthropic_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	anthropicapi "weave-os/router/internal/api/anthropic"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

func gatewayKey(provider string, aliases map[string]string) *auth.ExternalAPIKey {
	return &auth.ExternalAPIKey{Provider: provider, Plaintext: []byte("synthetic-gateway-key"), ModelAliases: aliases}
}

func serveCompactRouteWithKeys(t *testing.T, decision router.Decision, routeAliases map[string]string, keys ...*auth.ExternalAPIKey) map[string]any {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		overrides := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact)}}
		ctx := flags.WithOverrides(c.Request.Context(), overrides)
		ctx = requestcontext.WithRouteDecisionModelAliases(ctx, routeAliases)
		ctx = context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, keys)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	engine.POST("/v1/route", anthropicapi.RouteHandler(newTestService(&fakeRouter{decision: decision}, "", nil), nil, compactRouteModelName))
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", bytes.NewReader([]byte(compactRouteBody))))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	return got
}

func TestRouteHandler_CompactReturnsTheServingGatewayKeysModelAlias(t *testing.T) {
	decision := router.Decision{Provider: providers.ProviderAnthropicGateway, Model: "claude-sonnet-5-5"}

	got := serveCompactRouteWithKeys(t, decision, nil,
		gatewayKey(providers.ProviderAnthropicGateway, map[string]string{"claude-sonnet-5-5": "gateway-sonnet"}),
		gatewayKey(providers.ProviderOpenAIGateway, map[string]string{"claude-sonnet-5-5": "other-gateway-sonnet"}))

	assert.Equal(t, "gateway-sonnet", got["model"])
}

func TestRouteHandler_CompactInstallationModelAliasOverridesTheGatewayKeysAlias(t *testing.T) {
	decision := router.Decision{Provider: providers.ProviderAnthropicGateway, Model: "claude-sonnet-5-5"}

	got := serveCompactRouteWithKeys(t, decision, map[string]string{"claude-sonnet-5-5": "installation-sonnet"},
		gatewayKey(providers.ProviderAnthropicGateway, map[string]string{"claude-sonnet-5-5": "gateway-sonnet"}))

	assert.Equal(t, "installation-sonnet", got["model"])
}

func TestRouteHandler_CompactIgnoresAliasesOfKeysThatAreNotTheServingGateway(t *testing.T) {
	cases := map[string]struct {
		decision router.Decision
		key      *auth.ExternalAPIKey
	}{
		"direct provider key": {
			decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-5-5"},
			key:      gatewayKey(providers.ProviderAnthropic, map[string]string{"claude-sonnet-5-5": "deployment-sonnet"}),
		},
		"another gateway": {
			decision: router.Decision{Provider: providers.ProviderAnthropicGateway, Model: "claude-sonnet-5-5"},
			key:      gatewayKey(providers.ProviderOpenAIGateway, map[string]string{"claude-sonnet-5-5": "other-gateway-sonnet"}),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := serveCompactRouteWithKeys(t, tc.decision, nil, tc.key)

			assert.Equal(t, "claude-sonnet-5-5", got["model"])
		})
	}
}

var compactRouteModelName = proxy.CompactRouteModelName
