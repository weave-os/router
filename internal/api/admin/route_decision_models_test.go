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
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type routeDecisionAliasesRepo struct {
	fastModeInstallationRepo
	stored  map[string]string
	written bool
}

func (r *routeDecisionAliasesRepo) UpdateRouteRequestsPerMinute(context.Context, string, *int) error {
	return nil
}

func (r *routeDecisionAliasesRepo) UpdateRouteDecisionModelAliases(_ context.Context, externalID, _ string, aliases map[string]string) error {
	r.stored = aliases
	r.written = true
	r.externalID = externalID
	return nil
}

func routeDecisionModelsEngine(repo *routeDecisionAliasesRepo, installation *auth.Installation, roster admin.HMMRosterSource) *gin.Engine {
	gin.SetMode(gin.TestMode)
	authSvc := auth.NewService(repo, nil, nil, nil, auth.NoOpAPIKeyCache{}, nil, func() time.Time { return time.Unix(0, 0) })
	inject := func(c *gin.Context) { c.Set("router_installation", installation) }
	engine := gin.New()
	engine.GET("/admin/v1/route-decision-models", inject, admin.GetRouteDecisionModelsHandler(authSvc))
	engine.PUT("/admin/v1/route-decision-models", inject, admin.UpdateRouteDecisionModelsHandler(authSvc, roster, proxy.ResolveModelName))
	return engine
}

func putRouteDecisionModels(t *testing.T, engine *gin.Engine, aliases map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]any{"model_aliases": aliases})
	require.NoError(t, err)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/admin/v1/route-decision-models", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

var routeDecisionRoster = &fakeHMMRoster{entries: []router.DeployedEntry{
	{Model: "gpt-6-luna", Provider: providers.ProviderOpenAI},
	{Model: "claude-opus-5-5", Provider: providers.ProviderAnthropic},
}}

func TestGetRouteDecisionModelsHandler_ReturnsTheStoredAliases(t *testing.T) {
	installation := &auth.Installation{ID: "inst-1", RouteDecisionModelAliases: map[string]string{"gpt-6-luna": "openai-gpt-6-luna"}}
	engine := routeDecisionModelsEngine(&routeDecisionAliasesRepo{}, installation, routeDecisionRoster)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/v1/route-decision-models", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"model_aliases":{"gpt-6-luna":"openai-gpt-6-luna"}}`, rec.Body.String())
}

func TestGetRouteDecisionModelsHandler_UnsetIsAnEmptyMap(t *testing.T) {
	engine := routeDecisionModelsEngine(&routeDecisionAliasesRepo{}, &auth.Installation{ID: "inst-1"}, routeDecisionRoster)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/v1/route-decision-models", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"model_aliases":{}}`, rec.Body.String())
}

func TestUpdateRouteDecisionModelsHandler_PersistsValidatedAliases(t *testing.T) {
	repo := &routeDecisionAliasesRepo{}
	engine := routeDecisionModelsEngine(repo, &auth.Installation{ID: "inst-1", ExternalID: "org-1"}, routeDecisionRoster)

	rec := putRouteDecisionModels(t, engine, map[string]string{" gpt-6-luna ": "openai-gpt-6-luna", "claude-opus-5-5": "claude-opus-5-5"})

	require.Equal(t, http.StatusOK, rec.Code)
	want := map[string]string{"gpt-6-luna": "openai-gpt-6-luna", "claude-opus-5-5": "claude-opus-5-5"}
	assert.Equal(t, want, repo.stored)
	assert.Equal(t, "org-1", repo.externalID)
	assert.JSONEq(t, `{"model_aliases":{"gpt-6-luna":"openai-gpt-6-luna","claude-opus-5-5":"claude-opus-5-5"}}`, rec.Body.String())
}

func TestUpdateRouteDecisionModelsHandler_EmptyMapClears(t *testing.T) {
	repo := &routeDecisionAliasesRepo{}
	engine := routeDecisionModelsEngine(repo, &auth.Installation{ID: "inst-1"}, routeDecisionRoster)

	rec := putRouteDecisionModels(t, engine, map[string]string{})

	require.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, repo.written)
	assert.Nil(t, repo.stored)
	assert.JSONEq(t, `{"model_aliases":{}}`, rec.Body.String())
}

func TestUpdateRouteDecisionModelsHandler_RejectsInvalidEntries(t *testing.T) {
	for name, aliases := range map[string]map[string]string{
		"model outside the deployed roster": {"claude-haiku-5-5": "gw-haiku"},
		"empty alias":                       {"gpt-6-luna": ""},
		"routing model alias":               {"gpt-6-luna": "weave-auto"},
		"duplicate alias":                   {"gpt-6-luna": "gw", "claude-opus-5-5": "gw"},
		"alias names another catalog model": {"gpt-6-luna": "Claude.Opus.5.5"},
	} {
		repo := &routeDecisionAliasesRepo{}
		engine := routeDecisionModelsEngine(repo, &auth.Installation{ID: "inst-1"}, routeDecisionRoster)

		rec := putRouteDecisionModels(t, engine, aliases)

		assert.Equal(t, http.StatusBadRequest, rec.Code, name)
		assert.False(t, repo.written, name)
	}
}

func TestUpdateRouteDecisionModelsHandler_RosterUnavailableIs503(t *testing.T) {
	repo := &routeDecisionAliasesRepo{}
	engine := routeDecisionModelsEngine(repo, &auth.Installation{ID: "inst-1"}, &fakeHMMRoster{err: errors.New("policy not loaded")})

	rec := putRouteDecisionModels(t, engine, map[string]string{"gpt-6-luna": "openai-gpt-6-luna"})

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.False(t, repo.written)
}
