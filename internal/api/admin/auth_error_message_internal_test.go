package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/telemetry/capture"
)

func TestPublicAuthErrorMessage(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "leading_auth_prefix",
			err:  fmt.Errorf("%w: %q", auth.ErrUnknownModel, "bad-model"),
			want: `unknown model id: "bad-model"`,
		},
		{
			name: "nested_auth_prefix",
			err:  fmt.Errorf("%w: %w", auth.ErrInvalidAnthropicFederation, auth.ErrInvalidBaseURL),
			want: "invalid Anthropic workload federation configuration: invalid base url",
		},
		{
			name: "context_wrapped_auth_prefix",
			err:  fmt.Errorf("validate: %w: %q", auth.ErrUnknownProvider, "bad-provider"),
			want: `validate: unknown provider: "bad-provider"`,
		},
		{
			name: "keypair_detail_preserved",
			err:  fmt.Errorf("%w: private key is not PEM encoded", auth.ErrInvalidKeypairAuth),
			want: "invalid keypair auth: private key is not PEM encoded",
		},
		{
			name: "bare_auth_prefix_fallback",
			err:  errors.New("auth:   "),
			want: "Invalid request.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := publicAuthErrorMessage(tc.err)
			assert.Equal(t, tc.want, got)
			assert.False(t, strings.HasPrefix(got, "auth:"))
			assert.NotContains(t, got, ": auth: ")
		})
	}
}

type staticRosterForErrorTest struct{}

func (staticRosterForErrorTest) HMMDeployedModels(context.Context) ([]router.DeployedEntry, error) {
	return []router.DeployedEntry{
		{Model: "claude-opus-5", Provider: providers.ProviderAnthropic},
	}, nil
}

type staticRoutableForErrorTest struct{}

func (staticRoutableForErrorTest) RoutableModels() map[string]struct{} {
	return map[string]struct{}{"claude-opus-5": {}}
}

func TestAdminHandlers400_DoNotLeakAuthPackagePrefix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	authSvc := auth.NewService(nil, nil, nil, nil, auth.NoOpAPIKeyCache{}, nil, func() time.Time { return time.Unix(0, 0) })
	roster := staticRosterForErrorTest{}
	engine := gin.New()
	withInstallation := func(c *gin.Context) {
		c.Set("router_installation", &auth.Installation{ID: "inst-1", ExternalID: "org-1"})
	}
	resolveModel := func(name string) (string, bool) { return "", false }

	engine.PUT("/admin/v1/excluded-models", withInstallation, UpdateExcludedModelsHandler(authSvc, nil))
	engine.PUT("/admin/v1/excluded-providers", withInstallation, UpdateExcludedProvidersHandler(authSvc, roster, nil))
	engine.PUT("/admin/v1/allowed-models", withInstallation, UpdateAllowedModelsHandler(authSvc, staticRoutableForErrorTest{}))
	engine.PUT("/admin/v1/preferred-provider", withInstallation, UpdatePreferredProviderHandler(authSvc, roster, nil))
	engine.PUT("/admin/v1/fast-mode-models", withInstallation, UpdateFastModeModelsHandler(authSvc))
	engine.PUT("/admin/v1/route-decision-models", withInstallation, UpdateRouteDecisionModelsHandler(authSvc, roster, resolveModel))
	engine.PUT("/admin/v1/content-capture", withInstallation, UpdateContentCaptureHandler(authSvc, capture.Mode(0)))
	engine.POST("/admin/v1/upstream-models", DiscoverModelsHandler(nil))
	engine.PUT("/admin/v1/external-keys/:id/funding-priority", withInstallation, UpdateExternalKeyFundingPriorityHandler(authSvc))
	engine.PUT("/internal/v1/installations/:installationID/route-rate-limit", InternalSetRouteRateLimitHandler(authSvc))

	cases := []struct {
		name      string
		method    string
		path      string
		payload   map[string]any
		wantMatch string
	}{
		{"excluded_models", http.MethodPut, "/admin/v1/excluded-models", map[string]any{"excluded": []string{"nonexistent-model"}}, "unknown model"},
		{"excluded_providers", http.MethodPut, "/admin/v1/excluded-providers", map[string]any{"excluded": []string{providers.ProviderFireworks}}, "unknown provider"},
		{"allowed_models", http.MethodPut, "/admin/v1/allowed-models", map[string]any{"allowed": []string{"nonexistent-model"}}, "unknown model"},
		{"preferred_provider", http.MethodPut, "/admin/v1/preferred-provider", map[string]any{"preferred": providers.ProviderFireworks}, "unknown provider"},
		{"fast_mode_models", http.MethodPut, "/admin/v1/fast-mode-models", map[string]any{"fast_mode": []string{"claude-haiku-4-5"}}, "fast tier"},
		{"route_decision_models", http.MethodPut, "/admin/v1/route-decision-models", map[string]any{"model_aliases": map[string]string{"nonexistent-model": "alias"}}, "unknown model"},
		{"content_capture", http.MethodPut, "/admin/v1/content-capture", map[string]any{"mode": "invalid-mode"}, "capture mode"},
		{"discover_models_bad_base_url", http.MethodPost, "/admin/v1/upstream-models", map[string]any{"provider": providers.ProviderOpenAI, "key": "sk-test", "base_url": "not-a-url"}, "absolute http(s) URL"},
		{"external_key_funding_priority", http.MethodPut, "/admin/v1/external-keys/key-1/funding-priority", map[string]any{"funding_priority": "bogus"}, "funding"},
		{"internal_route_rate_limit", http.MethodPut, "/internal/v1/installations/inst-1/route-rate-limit", map[string]any{"requests_per_minute": 0}, "route requests per minute"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.payload)
			require.NoError(t, err)
			req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)

			require.Equal(t, http.StatusBadRequest, rec.Code)
			var body map[string]string
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			assert.NotContains(t, body["error"], "auth:")
			assert.Contains(t, body["error"], tc.wantMatch)
		})
	}
}

func TestWriteUpstreamGatewayIssuerError_DoesNotLeakAuthPrefix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	writeUpstreamGatewayIssuerError(c, "save", fmt.Errorf("%w: issuer must be https", auth.ErrInvalidUpstreamGatewayIssuer))

	require.Equal(t, http.StatusBadRequest, rec.Code)
	var body map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.False(t, strings.HasPrefix(body["error"], "auth:"))
	assert.Contains(t, body["error"], "issuer must be https")
}
