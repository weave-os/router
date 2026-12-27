package server_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/server"
	"weave-os/router/internal/sse"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubMessagesProxy struct {
	fn func(ctx context.Context, body []byte, w http.ResponseWriter, r *http.Request) error
}

func (s stubMessagesProxy) ProxyMessages(ctx context.Context, body []byte, w http.ResponseWriter, r *http.Request) error {
	return s.fn(ctx, body, w, r)
}

type edgeHeadersInstallations struct{ auth.InstallationRepository }

func (edgeHeadersInstallations) MarkFirstRequestServed(context.Context, string) error { return nil }

type edgeHeadersKeys struct{ auth.APIKeyRepository }

func (edgeHeadersKeys) GetActiveByHashWithInstallation(context.Context, string) (*auth.APIKey, *auth.Installation, error) {
	servedAt := time.Unix(1700000000, 0)
	return &auth.APIKey{
			ID:                  "key",
			InstallationID:      "installation",
			CredentialSubjectID: "subject",
			Scope:               auth.ScopeRouting,
		}, &auth.Installation{
			ID:                   "installation",
			ExternalID:           "synthetic-installation",
			FirstRequestServedAt: &servedAt,
		}, nil
}

func (edgeHeadersKeys) MarkUsed(context.Context, string) (bool, error) { return false, nil }

type edgeHeadersRouter struct{}

func (edgeHeadersRouter) Route(context.Context, router.Request) (router.Decision, error) {
	return router.Decision{}, router.ErrNoEligibleProvider
}

func newEdgeHeadersTestEngine(messagesOverride stubMessagesProxy) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(observability.Middleware())
	proxySvc := proxy.WithStrategyPorts(proxy.NewService(edgeHeadersRouter{}, dispatch.NewClients(nil), nil, nil, false, "", "", nil), hmm.ServingPorts())
	services := proxyServices(proxySvc)
	if messagesOverride.fn != nil {
		services.Messages = messagesOverride
	}
	authSvc := auth.NewService(edgeHeadersInstallations{}, edgeHeadersKeys{}, nil, nil, auth.NoOpAPIKeyCache{}, nil, time.Now).
		WithCredentialSubjectLookup(subscriptionBudgetOwners{})
	server.RegisterWithFeatures(
		engine,
		authSvc,
		services,
		nil,
		server.DeploymentModeSelfHosted,
		nil,
		nil,
		nil,
		nil,
		server.Features{},
	)
	return engine
}

func TestResponseHeadersGlobalNosniff(t *testing.T) {
	engine := newEdgeHeadersTestEngine(stubMessagesProxy{})

	cases := []struct {
		name       string
		method     string
		path       string
		wantStatus int
		wantLoc    string
	}{
		{name: "health", method: http.MethodGet, path: "/health", wantStatus: http.StatusOK},
		{name: "root redirect", method: http.MethodGet, path: "/", wantStatus: http.StatusFound, wantLoc: "/ui"},
		{name: "json api version", method: http.MethodGet, path: "/v1/version", wantStatus: http.StatusOK},
		{name: "json api messages unauthenticated", method: http.MethodPost, path: "/v1/messages", wantStatus: http.StatusUnauthorized},
		{name: "admin config", method: http.MethodGet, path: "/admin/v1/config", wantStatus: http.StatusServiceUnavailable},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
			engine.ServeHTTP(rec, req)

			assert.Equal(t, tc.wantStatus, rec.Code)
			assert.Equal(t, []string{"nosniff"}, rec.Header().Values("X-Content-Type-Options"))
			if tc.wantLoc != "" {
				assert.Equal(t, tc.wantLoc, rec.Header().Get("Location"))
			}
		})
	}
}

func TestResponseHeadersExposeRequestIDInCORS(t *testing.T) {
	engine := newEdgeHeadersTestEngine(stubMessagesProxy{})
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/version", nil)

	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotEmpty(t, rec.Header().Get("X-Request-Id"))

	values := rec.Header().Values("Access-Control-Expose-Headers")
	require.Len(t, values, 1)

	var exposed []string
	for part := range strings.SplitSeq(values[0], ",") {
		exposed = append(exposed, strings.TrimSpace(part))
	}

	want := []string{
		requestcontext.HeaderRouterDecision,
		requestcontext.HeaderRouterSwitchReason,
		requestcontext.HeaderRouterSwitchContext,
		requestcontext.HeaderRouterForceModelSkipped,
		requestcontext.HeaderRouterProvider,
		requestcontext.HeaderRouterModel,
		requestcontext.HeaderRouterContextWindow,
		requestcontext.HeaderRouterFallbackFrom,
		requestcontext.HeaderRouterFallbackAttempt,
		requestcontext.HeaderRouterCostUSD,
		requestcontext.HeaderRouterCostInputUSD,
		requestcontext.HeaderRouterCostOutputUSD,
		requestcontext.HeaderRouterCacheReadTokens,
		requestcontext.HeaderRouterCacheCreationTokens,
		requestcontext.HeaderRouterToolChoiceDowngraded,
		"X-Request-Id",
	}
	assert.ElementsMatch(t, want, exposed)
}

func TestResponseHeadersPreservesUIStaticAndHTMLResponses(t *testing.T) {
	tmp := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(tmp, "assets", "ui", "_next", "static"), 0o750))
	const indexHTML = "<!doctype html><html><body>dashboard</body></html>"
	const appJS = "console.log('weave');"
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "assets", "ui", "index.html"), []byte(indexHTML), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "assets", "ui", "_next", "static", "app.js"), []byte(appJS), 0o600))
	t.Chdir(tmp)

	engine := newEdgeHeadersTestEngine(stubMessagesProxy{})

	htmlRec := httptest.NewRecorder()
	engine.ServeHTTP(htmlRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/ui", nil))
	require.Equal(t, http.StatusOK, htmlRec.Code)
	assert.Contains(t, htmlRec.Header().Get("Content-Type"), "text/html")
	assert.Equal(t, indexHTML, htmlRec.Body.String())
	assert.Equal(t, []string{"nosniff"}, htmlRec.Header().Values("X-Content-Type-Options"))

	jsRec := httptest.NewRecorder()
	engine.ServeHTTP(jsRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/ui/_next/static/app.js", nil))
	require.Equal(t, http.StatusOK, jsRec.Code)
	assert.Contains(t, jsRec.Header().Get("Content-Type"), "javascript")
	assert.Equal(t, appJS, jsRec.Body.String())
	assert.Equal(t, []string{"nosniff"}, jsRec.Header().Values("X-Content-Type-Options"))
}

func TestResponseHeadersPreservesAuthenticatedInferenceJSONAndSSE(t *testing.T) {
	t.Run("json response", func(t *testing.T) {
		const payload = `{"id":"msg-1","type":"message"}`
		engine := newEdgeHeadersTestEngine(stubMessagesProxy{fn: func(_ context.Context, _ []byte, w http.ResponseWriter, _ *http.Request) error {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, err := w.Write([]byte(payload))
			return err
		}})

		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-6","messages":[]}`))
		req.Header.Set("Authorization", "Bearer rk_synthetic")
		req.Header.Set("Content-Type", "application/json")

		engine.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
		assert.Equal(t, payload, rec.Body.String())
		assert.Equal(t, []string{"nosniff"}, rec.Header().Values("X-Content-Type-Options"))
		assert.NotEmpty(t, rec.Header().Get("X-Request-Id"))
		assert.Len(t, rec.Header().Values("Access-Control-Expose-Headers"), 1)
	})

	t.Run("sse stream remains idempotent with sse writer", func(t *testing.T) {
		const sseEvent = "event: ping\ndata: {\"type\":\"ping\"}\n\n"
		engine := newEdgeHeadersTestEngine(stubMessagesProxy{fn: func(_ context.Context, _ []byte, w http.ResponseWriter, _ *http.Request) error {
			w.Header().Set("Content-Type", "text/event-stream")
			sse.PrepareJSONResponse(w)
			w.WriteHeader(http.StatusOK)
			_, err := sse.WriteJSONChunk(w, []byte(sseEvent))
			return err
		}})

		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-6","stream":true,"messages":[]}`))
		req.Header.Set("Authorization", "Bearer rk_synthetic")
		req.Header.Set("Content-Type", "application/json")

		engine.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))
		assert.Equal(t, sseEvent, rec.Body.String())
		assert.Equal(t, []string{"nosniff"}, rec.Header().Values("X-Content-Type-Options"))
		assert.Len(t, rec.Header().Values("Access-Control-Expose-Headers"), 1)
	})
}

func TestResponseHeadersBlindExperimentAndGatewayStillStripExposeHeaders(t *testing.T) {
	engine := newEdgeHeadersTestEngine(stubMessagesProxy{})

	cases := []struct {
		name string
		ctx  func(context.Context) context.Context
	}{
		{
			name: "blind experiment",
			ctx: func(base context.Context) context.Context {
				return context.WithValue(base, auth.BlindExperimentContextKey{}, auth.BlindExperimentState{
					Active: true,
					Arm:    auth.BlindExperimentArmRouterOn,
				})
			},
		},
		{
			name: "upstream gateway",
			ctx: func(base context.Context) context.Context {
				return requestcontext.WithUpstreamGateway(base, requestcontext.UpstreamGatewaySession{}, http.Header{})
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			ctx := tc.ctx(t.Context())
			w, finish := ingress.WithBlindExperimentWriter(ctx, rec, []byte(`{"model":"claude-opus-4-7"}`))
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/version", nil)

			engine.ServeHTTP(w, req)
			finish()

			assert.Empty(t, rec.Header().Get("Access-Control-Expose-Headers"))
			assert.Equal(t, []string{"nosniff"}, rec.Header().Values("X-Content-Type-Options"))
			assert.NotEmpty(t, rec.Header().Get("X-Request-Id"))
		})
	}
}
