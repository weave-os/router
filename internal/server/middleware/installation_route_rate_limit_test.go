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

func (s *countingWindowStore) AddRequests(_ context.Context, _ ratelimit.WindowKey, windowStart, previousWindowStart time.Time, count int64) (ratelimit.WindowTotals, error) {
	s.counts[windowStart] += count
	return ratelimit.WindowTotals{Current: s.counts[windowStart], Previous: s.counts[previousWindowStart]}, nil
}

func (*countingWindowStore) DeleteWindowsBefore(context.Context, time.Time) error { return nil }

func routeRateLimitEngine(limiter RouteRateLimiter, installation *auth.Installation) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.POST("/v1/route",
		func(c *gin.Context) {
			if installation != nil {
				c.Set(ctxKeyInstallation, installation)
			}
		},
		WithInstallationRouteRateLimit(limiter),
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
	engine := routeRateLimitEngine(limiter, &auth.Installation{ID: "11111111-1111-1111-1111-111111111111", RouteRequestsPerMinute: &perMinute})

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

func TestInstallationRouteRateLimitSkipsInstallationsWithoutLimit(t *testing.T) {
	limiter := ratelimit.NewSharedLimiter(&countingWindowStore{counts: map[time.Time]int64{}}, nil, nil)
	for _, installation := range []*auth.Installation{nil, {ID: "11111111-1111-1111-1111-111111111111"}} {
		engine := routeRateLimitEngine(limiter, installation)
		for range 3 {
			rec := postRoute(t, engine)
			require.Equal(t, http.StatusOK, rec.Code)
			assert.Empty(t, rec.Header().Get("X-RateLimit-Limit"))
		}
	}
}
