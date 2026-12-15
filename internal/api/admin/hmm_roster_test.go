package admin_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/api/admin"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/policy"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeRosterSource struct {
	snapshot policy.RosterSnapshot
}

func (f fakeRosterSource) ClusterRoster(context.Context, router.Strategy) (policy.RosterSnapshot, error) {
	return f.snapshot, nil
}

func TestHMMRosterHandler_PreservesRosterArmsAndCatalogModels(t *testing.T) {
	gin.SetMode(gin.TestMode)

	engine := gin.New()
	engine.GET("/v1/router/hmm-roster", admin.HMMRosterHandler(map[router.Strategy]policy.RosterSource{router.StrategyHMM: fakeRosterSource{
		snapshot: policy.RosterSnapshot{
			RosterSHA256: "sha-1",
			Clusters: map[string][]string{
				"high": {
					"anthropic/claude-opus-5:xhigh",
					"x-ai/grok-4.6",
				},
			},
		},
	}}, hmm.CatalogIDForRoster))

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/router/hmm-roster", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Clusters []struct {
			Arms   []string `json:"arms"`
			Models []string `json:"models"`
		} `json:"clusters"`
		RosterSHA256 string `json:"roster_sha256"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Clusters, 1)
	assert.Equal(t, "sha-1", body.RosterSHA256)
	assert.Equal(t, []string{
		"anthropic/claude-opus-5:xhigh",
		"x-ai/grok-4.6",
	}, body.Clusters[0].Arms)
	assert.Equal(t, []string{"claude-opus-5", "grok-4.6"}, body.Clusters[0].Models)
}

func TestHMMRosterHandler_SelectsBetaPolicy(t *testing.T) {
	gin.SetMode(gin.TestMode)

	engine := gin.New()
	engine.GET("/v1/router/hmm-roster", admin.HMMRosterHandler(map[router.Strategy]policy.RosterSource{
		router.StrategyHMM:     fakeRosterSource{snapshot: policy.RosterSnapshot{Lane: "stable", Clusters: map[string][]string{"high": {"openai/gpt-5.6-sol"}}}},
		router.StrategyHMMBeta: fakeRosterSource{snapshot: policy.RosterSnapshot{Lane: "beta", Clusters: map[string][]string{"high": {"x-ai/grok-4.6"}}}},
	}, hmm.CatalogIDForRoster))

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/router/hmm-roster?strategy=hmm_beta", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Lane string `json:"lane"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "beta", body.Lane)
}

func TestHMMRosterHandler_RejectsUnsupportedStrategy(t *testing.T) {
	gin.SetMode(gin.TestMode)

	engine := gin.New()
	engine.GET("/v1/router/hmm-roster", admin.HMMRosterHandler(map[router.Strategy]policy.RosterSource{
		router.StrategyHMM: fakeRosterSource{},
	}, hmm.CatalogIDForRoster))

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/router/hmm-roster?strategy=cluster", nil))

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

type recordingRosterSource struct {
	got        router.Strategy
	byStrategy map[router.Strategy]policy.RosterSnapshot
}

func (r *recordingRosterSource) ClusterRoster(_ context.Context, strategy router.Strategy) (policy.RosterSnapshot, error) {
	r.got = strategy
	return r.byStrategy[strategy], nil
}

func TestHMMRosterHandler_PassesRequestedStrategyToClusterRoster(t *testing.T) {
	gin.SetMode(gin.TestMode)
	snapshots := map[router.Strategy]policy.RosterSnapshot{
		router.StrategyHMM:          {Lane: "stable", RosterSHA256: "sha-hmm"},
		router.StrategyHMMEmbedding: {Lane: "embedding", RosterSHA256: "sha-emb"},
		router.StrategyHMMBeta:      {Lane: "beta", RosterSHA256: "sha-beta"},
	}
	cases := []struct {
		name         string
		query        string
		wantStrategy router.Strategy
		wantSHA      string
	}{
		{name: "empty defaults to hmm", query: "", wantStrategy: router.StrategyHMM, wantSHA: "sha-hmm"},
		{name: "hmm passes hmm", query: "?strategy=hmm", wantStrategy: router.StrategyHMM, wantSHA: "sha-hmm"},
		{name: "hmm_embedding normalizes to hmm", query: "?strategy=hmm_embedding", wantStrategy: router.StrategyHMM, wantSHA: "sha-hmm"},
		{name: "hmm_beta passes hmm_beta", query: "?strategy=hmm_beta", wantStrategy: router.StrategyHMMBeta, wantSHA: "sha-beta"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			shared := &recordingRosterSource{byStrategy: snapshots}
			engine := gin.New()
			engine.GET("/v1/router/hmm-roster", admin.HMMRosterHandler(map[router.Strategy]policy.RosterSource{
				router.StrategyHMM:     shared,
				router.StrategyHMMBeta: shared,
			}, hmm.CatalogIDForRoster))

			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/router/hmm-roster"+tc.query, nil))

			require.Equal(t, http.StatusOK, rec.Code)
			assert.Equal(t, tc.wantStrategy, shared.got)
			var body struct {
				RosterSHA256 string `json:"roster_sha256"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			assert.Equal(t, tc.wantSHA, body.RosterSHA256)
		})
	}
}
