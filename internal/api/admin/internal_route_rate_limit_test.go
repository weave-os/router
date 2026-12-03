package admin_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"weave-os/router/internal/api/admin"
	"weave-os/router/internal/auth"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const routeRateLimitInstallationID = "11111111-1111-1111-1111-111111111111"

type routeRateLimitRepo struct {
	fastModeInstallationRepo
	installationID string
	stored         *int
	writes         int
}

func (r *routeRateLimitRepo) UpdateRouteRequestsPerMinute(_ context.Context, id string, perMinute *int) error {
	if id != routeRateLimitInstallationID {
		return auth.ErrInstallationNotFound
	}
	r.installationID, r.stored = id, perMinute
	r.writes++
	return nil
}

func putRouteRateLimit(t *testing.T, repo *routeRateLimitRepo, installationID, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	authSvc := auth.NewService(repo, nil, nil, nil, auth.NoOpAPIKeyCache{}, nil, func() time.Time { return time.Unix(0, 0) })
	engine := gin.New()
	engine.PUT("/internal/v1/installations/:installationID/route-rate-limit", admin.InternalSetRouteRateLimitHandler(authSvc))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/internal/v1/installations/"+installationID+"/route-rate-limit", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestInternalSetRouteRateLimitStoresLimit(t *testing.T) {
	repo := &routeRateLimitRepo{}
	rec := putRouteRateLimit(t, repo, routeRateLimitInstallationID, `{"requests_per_minute":10000}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotNil(t, repo.stored)
	assert.Equal(t, 10000, *repo.stored)
	assert.JSONEq(t, `{"installation_id":"`+routeRateLimitInstallationID+`","requests_per_minute":10000}`, rec.Body.String())
}

func TestInternalSetRouteRateLimitClearsLimit(t *testing.T) {
	repo := &routeRateLimitRepo{}
	rec := putRouteRateLimit(t, repo, routeRateLimitInstallationID, `{"requests_per_minute":null}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 1, repo.writes)
	assert.Nil(t, repo.stored)
}

func TestInternalSetRouteRateLimitRejectsInvalidLimits(t *testing.T) {
	for _, body := range []string{`{"requests_per_minute":0}`, `{"requests_per_minute":-5}`, `{"requests_per_minute":10000001}`, `not json`, `{}`, `{"request_per_minute":null}`, `{"requests_per_minute":"10"}`} {
		repo := &routeRateLimitRepo{}
		rec := putRouteRateLimit(t, repo, routeRateLimitInstallationID, body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, body)
		assert.Zero(t, repo.writes, body)
	}
}

func TestInternalSetRouteRateLimitUnknownInstallation(t *testing.T) {
	rec := putRouteRateLimit(t, &routeRateLimitRepo{}, "22222222-2222-2222-2222-222222222222", `{"requests_per_minute":10}`)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}
