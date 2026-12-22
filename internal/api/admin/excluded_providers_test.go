package admin_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"weave-os/router/internal/api/admin"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func excludedProvidersEngine(models admin.HMMRosterSource) *gin.Engine {
	gin.SetMode(gin.TestMode)
	svc := auth.NewService(nil, nil, nil, nil, auth.NoOpAPIKeyCache{}, nil, func() time.Time { return time.Unix(0, 0) })
	engine := gin.New()
	withInstallation := func(c *gin.Context) {
		c.Set("router_installation", &auth.Installation{ID: "inst-1", ExcludedProviders: []string{providers.ProviderOpenAI}})
	}
	engine.GET("/admin/v1/excluded-providers", withInstallation, admin.GetExcludedProvidersHandler(svc, models, nil))
	engine.PUT("/admin/v1/excluded-providers", withInstallation, admin.UpdateExcludedProvidersHandler(svc, models, nil))
	return engine
}

func hmmProviderRoster() *fakeHMMRoster {
	return &fakeHMMRoster{entries: []router.DeployedEntry{
		{Model: "gpt-5.4-mini", Provider: providers.ProviderOpenAI},
		{Model: "claude-opus-5", Provider: providers.ProviderAnthropic},
		{Model: "claude-haiku-4-5", Provider: providers.ProviderAnthropic},
	}}
}

func TestGetExcludedProvidersHandler_AvailableComesFromHMMRoster(t *testing.T) {
	rec := httptest.NewRecorder()
	excludedProvidersEngine(hmmProviderRoster()).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/v1/excluded-providers", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Available []string `json:"available"`
		Excluded  []string `json:"excluded"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, []string{
		providers.ProviderAnthropic,
		providers.ProviderConcentrate,
		providers.ProviderConcentrateAnthropic,
		providers.ProviderOpenAI,
		providers.ProviderOpenRouter,
	}, body.Available, "every provider bound to a deployed model is listed, including fallback-only bindings")
	assert.Equal(t, []string{providers.ProviderOpenAI}, body.Excluded)
}

func TestUpdateExcludedProvidersHandler_RejectsProviderOutsideHMMRoster(t *testing.T) {
	payload, _ := json.Marshal(map[string]any{"excluded": []string{providers.ProviderFireworks}})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/admin/v1/excluded-providers", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	excludedProvidersEngine(hmmProviderRoster()).ServeHTTP(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code, "a provider the serving roster never routes to is not a valid exclusion")
}

func TestUpdateExcludedProvidersHandler_RejectsGatewayProvider(t *testing.T) {
	payload, _ := json.Marshal(map[string]any{"excluded": []string{providers.ProviderOpenAIGateway}})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/admin/v1/excluded-providers", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	excludedProvidersEngine(hmmProviderRoster()).ServeHTTP(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code, "routing never subtracts a gateway, so storing its exclusion would be ignored")
}

func TestExcludedProvidersHandlers_RosterUnavailableIs503(t *testing.T) {
	engine := excludedProvidersEngine(&fakeHMMRoster{err: errors.New("policy not loaded")})

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/v1/excluded-providers", nil))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)

	payload, _ := json.Marshal(map[string]any{"excluded": []string{providers.ProviderOpenAI}})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/admin/v1/excluded-providers", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

type excludedProvidersInstallationRepo struct {
	fastModeInstallationRepo
	stored []string
}

func (r *excludedProvidersInstallationRepo) UpdateExcludedProviders(_ context.Context, _, _ string, providerNames []string) error {
	r.stored = append([]string{}, providerNames...)
	return nil
}

func TestExcludedProviders_RetiredExclusionDoesNotBlockEdits(t *testing.T) {
	repo := &excludedProvidersInstallationRepo{}
	svc := auth.NewService(repo, nil, nil, nil, auth.NoOpAPIKeyCache{}, nil, time.Now)
	installation := &auth.Installation{ID: "inst-1", ExcludedProviders: []string{providers.ProviderMakora, providers.ProviderOpenAI}}
	engine := gin.New()
	engine.Use(func(c *gin.Context) { c.Set("router_installation", installation) })
	const path = "/admin/v1/excluded-providers"
	engine.GET(path, admin.GetExcludedProvidersHandler(svc, hmmProviderRoster(), nil))
	engine.PUT(path, admin.UpdateExcludedProvidersHandler(svc, hmmProviderRoster(), nil))

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Excluded []string `json:"excluded"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, []string{providers.ProviderOpenAI}, body.Excluded)

	save := func(excluded ...string) int {
		payload, err := json.Marshal(map[string][]string{"excluded": excluded})
		require.NoError(t, err)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPut, path, bytes.NewReader(payload)))
		return rec.Code
	}
	assert.Equal(t, http.StatusOK, save(providers.ProviderMakora, providers.ProviderAnthropic))
	assert.Equal(t, []string{providers.ProviderAnthropic}, repo.stored)
	assert.Equal(t, http.StatusBadRequest, save(providers.ProviderMakora, "unknown"))
	installation.ExcludedProviders = repo.stored
	assert.Equal(t, http.StatusBadRequest, save(providers.ProviderMakora))
}

func TestUpdateExcludedProvidersHandler_SavesFallbackOnlyProvider(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &excludedProvidersInstallationRepo{}
	svc := auth.NewService(repo, nil, nil, nil, auth.NoOpAPIKeyCache{}, nil, func() time.Time { return time.Unix(0, 0) })
	engine := gin.New()
	engine.PUT("/admin/v1/excluded-providers", func(c *gin.Context) {
		c.Set("router_installation", &auth.Installation{ID: "inst-1"})
	}, admin.UpdateExcludedProvidersHandler(svc, hmmProviderRoster(), nil))

	payload, _ := json.Marshal(map[string]any{"excluded": []string{providers.ProviderConcentrate, providers.ProviderConcentrateAnthropic}})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/admin/v1/excluded-providers", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{providers.ProviderConcentrate, providers.ProviderConcentrateAnthropic}, repo.stored)
	var body struct {
		Excluded []string `json:"excluded"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, []string{providers.ProviderConcentrate, providers.ProviderConcentrateAnthropic}, body.Excluded)
}
