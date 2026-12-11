package server_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/server"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newEdgeHeadersTestEngine() *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	authSvc := auth.NewService(nil, nil, nil, nil, auth.NoOpAPIKeyCache{}, nil, time.Now)
	server.RegisterWithFeatures(
		engine,
		authSvc,
		server.Services{},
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
	engine := newEdgeHeadersTestEngine()

	cases := []struct {
		name   string
		method string
		path   string
	}{
		{name: "health", method: http.MethodGet, path: "/health"},
		{name: "json api version", method: http.MethodGet, path: "/v1/version"},
		{name: "json api messages unauthenticated", method: http.MethodPost, path: "/v1/messages"},
		{name: "admin config", method: http.MethodGet, path: "/admin/v1/config"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
			engine.ServeHTTP(rec, req)

			assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
		})
	}
}

func TestResponseHeadersExposeRequestIDInCORS(t *testing.T) {
	engine := newEdgeHeadersTestEngine()
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/version", nil)

	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	raw := rec.Header().Get("Access-Control-Expose-Headers")
	require.NotEmpty(t, raw)

	exposed := make(map[string]struct{})
	for part := range strings.SplitSeq(raw, ",") {
		exposed[strings.TrimSpace(part)] = struct{}{}
	}

	assert.Contains(t, exposed, "X-Request-Id")
	assert.Contains(t, exposed, requestcontext.HeaderRouterDecision)
	assert.Contains(t, exposed, requestcontext.HeaderRouterModel)
}

func TestResponseHeadersBlindExperimentStillStripsExposeHeaders(t *testing.T) {
	engine := newEdgeHeadersTestEngine()
	rec := httptest.NewRecorder()

	blindCtx := context.WithValue(
		t.Context(),
		auth.BlindExperimentContextKey{},
		auth.BlindExperimentState{Active: true, Arm: auth.BlindExperimentArmRouterOn},
	)
	w, finish := ingress.WithBlindExperimentWriter(blindCtx, rec, []byte(`{"model":"claude-opus-4-7"}`))
	req := httptest.NewRequestWithContext(blindCtx, http.MethodGet, "/v1/version", nil)

	engine.ServeHTTP(w, req)
	finish()

	assert.Empty(t, rec.Header().Get("Access-Control-Expose-Headers"))
	assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
}
