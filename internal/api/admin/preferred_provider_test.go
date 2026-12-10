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

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func preferredProviderEngine(models admin.HMMRosterSource, installation *auth.Installation, repo auth.InstallationRepository) *gin.Engine {
	return preferredProviderEngineWithOverride(models, installation, repo, nil)
}

func preferredProviderEngineWithOverride(models admin.HMMRosterSource, installation *auth.Installation, repo auth.InstallationRepository, exclusionOverrides admin.ProviderExclusionOverrideSource) *gin.Engine {
	gin.SetMode(gin.TestMode)
	svc := auth.NewService(repo, nil, nil, nil, auth.NoOpAPIKeyCache{}, nil, func() time.Time { return time.Unix(0, 0) })
	engine := gin.New()
	withInstallation := func(c *gin.Context) {
		c.Set("router_installation", installation)
	}
	engine.GET("/admin/v1/preferred-provider", withInstallation, admin.GetPreferredProviderHandler(svc, models))
	engine.PUT("/admin/v1/preferred-provider", withInstallation, admin.UpdatePreferredProviderHandler(svc, models, exclusionOverrides))
	return engine
}

type preferredProviderInstallationRepo struct {
	fastModeInstallationRepo
	stored    string
	updateErr error
}

func (r *preferredProviderInstallationRepo) UpdatePreferredProvider(_ context.Context, _, _ string, provider string) error {
	if r.updateErr != nil {
		return r.updateErr
	}
	r.stored = provider
	return nil
}

func putPreferred(t *testing.T, engine *gin.Engine, preferred string) *httptest.ResponseRecorder {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{"preferred": preferred})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/admin/v1/preferred-provider", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestUpdatePreferredProviderHandler_RejectsUnknownProvider(t *testing.T) {
	engine := preferredProviderEngine(hmmProviderRoster(), &auth.Installation{ID: "inst-1"}, &preferredProviderInstallationRepo{})
	assert.Equal(t, http.StatusBadRequest, putPreferred(t, engine, providers.ProviderFireworks).Code)
}

func TestUpdatePreferredProviderHandler_RejectsExcludedProvider(t *testing.T) {
	installation := &auth.Installation{ID: "inst-1", ExcludedProviders: []string{providers.ProviderOpenRouter}}
	engine := preferredProviderEngine(hmmProviderRoster(), installation, &preferredProviderInstallationRepo{})
	assert.Equal(t, http.StatusBadRequest, putPreferred(t, engine, providers.ProviderOpenRouter).Code, "an excluded provider can never serve, so preferring it would be a silent no-op")
}

type pinnedExclusions []string

func (p pinnedExclusions) HasExcludedProvidersOverride() bool { return true }

func (p pinnedExclusions) ExcludedProvidersOverride() []string { return p }

func TestUpdatePreferredProviderHandler_RejectsProviderPinnedOutByDeployment(t *testing.T) {
	repo := &preferredProviderInstallationRepo{}
	engine := preferredProviderEngineWithOverride(hmmProviderRoster(), &auth.Installation{ID: "inst-1"}, repo, pinnedExclusions{providers.ProviderOpenRouter})
	assert.Equal(t, http.StatusBadRequest, putPreferred(t, engine, providers.ProviderOpenRouter).Code)
	assert.Empty(t, repo.stored)
}

func TestUpdatePreferredProviderHandler_RejectsInstallationExclusionDuringDeploymentPin(t *testing.T) {
	repo := &preferredProviderInstallationRepo{}
	installation := &auth.Installation{ID: "inst-1", ExcludedProviders: []string{providers.ProviderOpenRouter}}
	engine := preferredProviderEngineWithOverride(hmmProviderRoster(), installation, repo, pinnedExclusions{providers.ProviderAnthropic})
	assert.Equal(t, http.StatusBadRequest, putPreferred(t, engine, providers.ProviderOpenRouter).Code)
	assert.Empty(t, repo.stored)
}

func TestUpdatePreferredProviderHandler_MapsRepositoryRejections(t *testing.T) {
	for updateErr, wantStatus := range map[error]int{
		auth.ErrPreferredProviderExcluded: http.StatusConflict,
		auth.ErrInstallationNotFound:      http.StatusNotFound,
	} {
		engine := preferredProviderEngine(hmmProviderRoster(), &auth.Installation{ID: "inst-1"}, &preferredProviderInstallationRepo{updateErr: updateErr})
		assert.Equal(t, wantStatus, putPreferred(t, engine, providers.ProviderOpenRouter).Code, updateErr.Error())
	}
}

func TestPreferredProviderHandlers_RosterUnavailableIs503(t *testing.T) {
	engine := preferredProviderEngine(&fakeHMMRoster{err: errors.New("policy not loaded")}, &auth.Installation{ID: "inst-1"}, &preferredProviderInstallationRepo{})

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/v1/preferred-provider", nil))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, http.StatusServiceUnavailable, putPreferred(t, engine, providers.ProviderOpenRouter).Code)
}

func TestUpdatePreferredProviderHandler_SavesAndClearsPreference(t *testing.T) {
	repo := &preferredProviderInstallationRepo{}
	engine := preferredProviderEngine(hmmProviderRoster(), &auth.Installation{ID: "inst-1"}, repo)

	rec := putPreferred(t, engine, providers.ProviderOpenRouter)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, providers.ProviderOpenRouter, repo.stored)

	rec = putPreferred(t, engine, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Empty(t, repo.stored, "an empty value clears the preference")
}

func TestGetPreferredProviderHandler_ReturnsStoredValue(t *testing.T) {
	installation := &auth.Installation{ID: "inst-1", PreferredProvider: providers.ProviderOpenRouter}
	engine := preferredProviderEngine(hmmProviderRoster(), installation, &preferredProviderInstallationRepo{})

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/v1/preferred-provider", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Preferred string `json:"preferred"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, providers.ProviderOpenRouter, body.Preferred)
}
