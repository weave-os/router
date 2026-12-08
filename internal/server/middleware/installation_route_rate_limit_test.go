package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/ratelimit"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type countingWindowStore struct{ counts map[time.Time]int64 }

func (s *countingWindowStore) AddRequests(_ context.Context, _ string, windowStart, previousWindowStart time.Time, count int64) (ratelimit.WindowTotals, error) {
	s.counts[windowStart] += count
	return ratelimit.WindowTotals{Current: s.counts[windowStart], Previous: s.counts[previousWindowStart]}, nil
}

func (*countingWindowStore) DeleteWindowsBefore(context.Context, time.Time) error { return nil }

func routeRateLimitEngine(limiter RouteRateLimiter, defaultPerMinute int, installation *auth.Installation) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.POST("/v1/route",
		func(c *gin.Context) {
			if installation != nil {
				c.Set(ctxKeyInstallation, installation)
			}
		},
		WithInstallationRouteRateLimit(limiter, defaultPerMinute),
		func(c *gin.Context) { c.Status(http.StatusOK) },
	)
	return engine
}

func postRoute(t *testing.T, engine *gin.Engine) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", nil))
	return rec
}

func TestInstallationRouteRateLimitRejectsWithRetryAfter(t *testing.T) {
	at := time.Date(2026, 1, 1, 12, 0, 50, 0, time.UTC)
	limiter := ratelimit.NewSharedLimiter(&countingWindowStore{counts: map[time.Time]int64{}}, func() time.Time { return at }, nil)
	perMinute := 2
	engine := routeRateLimitEngine(limiter, 1000, &auth.Installation{ID: "11111111-1111-1111-1111-111111111111", RouteRequestsPerMinute: &perMinute})

	for range perMinute {
		rec := postRoute(t, engine)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "2", rec.Header().Get("X-RateLimit-Limit"))
	}
	rec := postRoute(t, engine)
	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Equal(t, "40", rec.Header().Get("Retry-After"))
	assert.Equal(t, "0", rec.Header().Get("X-RateLimit-Remaining"))
	assert.JSONEq(t, `{"error":{"code":"rate_limited","message":"Installation route request limit exceeded. Retry after 40s."}}`, rec.Body.String())
}

func TestInstallationRouteRateLimitAppliesDefaultToInstallationsWithoutLimit(t *testing.T) {
	at := time.Date(2026, 1, 1, 12, 0, 50, 0, time.UTC)
	limiter := ratelimit.NewSharedLimiter(&countingWindowStore{counts: map[time.Time]int64{}}, func() time.Time { return at }, nil)
	engine := routeRateLimitEngine(limiter, 2, &auth.Installation{ID: "11111111-1111-1111-1111-111111111111"})

	for range 2 {
		rec := postRoute(t, engine)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "2", rec.Header().Get("X-RateLimit-Limit"))
	}
	assert.Equal(t, http.StatusTooManyRequests, postRoute(t, engine).Code)
}

func TestInstallationRouteRateLimitSkipsWithoutLimitOrDefault(t *testing.T) {
	limiter := ratelimit.NewSharedLimiter(&countingWindowStore{counts: map[time.Time]int64{}}, nil, nil)
	for _, installation := range []*auth.Installation{nil, {ID: "11111111-1111-1111-1111-111111111111"}} {
		engine := routeRateLimitEngine(limiter, 0, installation)
		for range 3 {
			rec := postRoute(t, engine)
			require.Equal(t, http.StatusOK, rec.Code)
			assert.Empty(t, rec.Header().Get("X-RateLimit-Limit"))
		}
	}
}

func TestInstallationRouteUsageRateLimitUsesItsOwnBucket(t *testing.T) {
	at := time.Date(2026, 1, 1, 12, 0, 50, 0, time.UTC)
	limiter := ratelimit.NewSharedLimiter(&countingWindowStore{counts: map[time.Time]int64{}}, func() time.Time { return at }, nil)
	perMinute := 1
	installation := &auth.Installation{ID: "11111111-1111-1111-1111-111111111111", RouteRequestsPerMinute: &perMinute}
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	setInstallation := func(c *gin.Context) { c.Set(ctxKeyInstallation, installation) }
	ok := func(c *gin.Context) { c.Status(http.StatusOK) }
	engine.POST("/v1/route", setInstallation, WithInstallationRouteRateLimit(limiter, 1000), ok)
	engine.POST("/v1/route/usage", setInstallation, WithInstallationRouteUsageRateLimit(limiter, 1000), ok)
	post := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, nil))
		return rec
	}

	require.Equal(t, http.StatusOK, post("/v1/route").Code)
	require.Equal(t, http.StatusTooManyRequests, post("/v1/route").Code)
	require.Equal(t, http.StatusOK, post("/v1/route/usage").Code, "usage callbacks must not spend the routing budget")
	limited := post("/v1/route/usage")
	require.Equal(t, http.StatusTooManyRequests, limited.Code)
	assert.NotEmpty(t, limited.Header().Get("Retry-After"))
	assert.Contains(t, limited.Body.String(), `"code":"rate_limited","message":"Installation route usage limit exceeded. Retry after `)
}
