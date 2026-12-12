package server_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/feedback"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/server"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestRecoveredPanicLogsWithoutRequestHeaders(t *testing.T) {
	previousMode := gin.Mode()
	previousOut, previousErr := gin.DefaultWriter, gin.DefaultErrorWriter
	t.Cleanup(func() {
		gin.SetMode(previousMode)
		gin.DefaultWriter, gin.DefaultErrorWriter = previousOut, previousErr
	})
	// Debug mode is gin's default when GIN_MODE is unset, and is where the
	// stock recovery middleware is most verbose.
	gin.SetMode(gin.DebugMode)
	var ginOutput bytes.Buffer
	gin.DefaultWriter, gin.DefaultErrorWriter = &ginOutput, &ginOutput

	engine := gin.New()
	server.RegisterWithFeatures(engine, nil, server.Services{}, nil, server.DeploymentModeManaged, nil, nil, nil, nil, server.Features{})
	engine.GET("/synthetic-panic", func(*gin.Context) { panic("synthetic handler failure") })

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	req := httptest.NewRequestWithContext(observability.WithLogger(t.Context(), logger), http.MethodGet, "/synthetic-panic", nil)
	headerValues := map[string]string{
		"X-Api-Key":           "rk_synthetic-api-key-value",
		auth.RouterKeyHeader:  "rk_synthetic-router-key-value",
		"X-Goog-Api-Key":      "rk_synthetic-goog-key-value",
		"Cookie":              "synthetic-cookie-value",
		"Authorization":       "Bearer synthetic-bearer-value",
		"X-Weave-Unrelated-1": "synthetic-extra-header-value",
	}
	for name, value := range headerValues {
		req.Header.Set(name, value)
	}
	rec := httptest.NewRecorder()

	engine.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, logs.String(), "synthetic handler failure", "the panic is recorded through the request logger")
	for name, value := range headerValues {
		assert.NotContains(t, logs.String(), value, name)
		assert.NotContains(t, ginOutput.String(), value, name)
	}
}

func TestAbortHandlerSentinelReachesNetHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	server.RegisterWithFeatures(engine, nil, server.Services{}, nil, server.DeploymentModeManaged, nil, nil, nil, nil, server.Features{})
	engine.GET("/synthetic-late-panic", func(c *gin.Context) {
		c.String(http.StatusOK, "partial")
		panic(http.ErrAbortHandler)
	})

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	req := httptest.NewRequestWithContext(observability.WithLogger(t.Context(), logger), http.MethodGet, "/synthetic-late-panic", nil)
	rec := httptest.NewRecorder()

	assert.PanicsWithValue(t, http.ErrAbortHandler, func() { engine.ServeHTTP(rec, req) })

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "partial", rec.Body.String())
	assert.NotContains(t, logs.String(), "goroutine ", "an aborted response is not logged with a stack")
}

func assertBrowserDocumentHeaders(t *testing.T, header http.Header) {
	t.Helper()
	assert.Equal(t, "DENY", header.Get("X-Frame-Options"))
	assert.Equal(t, "frame-ancestors 'none'", header.Get("Content-Security-Policy"))
	assert.Equal(t, "nosniff", header.Get("X-Content-Type-Options"))
	assert.Equal(t, "no-referrer", header.Get("Referrer-Policy"))
}

func TestSelfHostedDashboardRoutesSetBrowserDocumentHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	server.RegisterWithFeatures(engine, nil, server.Services{}, nil, server.DeploymentModeSelfHosted, nil, nil, nil, nil, server.Features{})

	for _, path := range []string{"/ui", "/ui/settings", "/ui/settings/"} {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		assertBrowserDocumentHeaders(t, rec.Header())
	}
}

func TestFeedbackRatePageSetsBrowserDocumentHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	links := feedback.NewLinks(nil, feedback.NewSigner("synthetic-feedback-secret", time.Hour), "", nil, time.Now)
	server.RegisterWithFeatures(engine, nil, server.Services{}, nil, server.DeploymentModeManaged, nil, nil, nil, nil, server.Features{FeedbackLinks: links})

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/feedback/rate?r=sideways", nil))

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assertBrowserDocumentHeaders(t, rec.Header())
}
