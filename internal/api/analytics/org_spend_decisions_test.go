package analytics_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"weave-os/router/internal/analytics"
	analyticsapi "weave-os/router/internal/api/analytics"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubOrgSpendRepo struct {
	rows  []analytics.OrgSpendDecision
	query analytics.OrgSpendDecisionQuery
}

func (r *stubOrgSpendRepo) GetOrgSpendDecisions(_ context.Context, q analytics.OrgSpendDecisionQuery) ([]analytics.OrgSpendDecision, error) {
	r.query = q
	return r.rows, nil
}

func serveOrgSpendDecisions(t *testing.T, repo *stubOrgSpendRepo, rawQuery string) *httptest.ResponseRecorder {
	t.Helper()
	now := time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC)
	engine := gin.New()
	engine.GET("/org-monthly-spend-decisions", analyticsapi.OrgSpendDecisionsHandler(analytics.NewOrgSpendDecisionService(repo, func() time.Time { return now })))
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/org-monthly-spend-decisions?"+rawQuery, nil))
	return rec
}

func TestOrgSpendDecisionsHandler_ReturnsRows(t *testing.T) {
	limit := int64(1_000_000)
	cost := int64(47)
	repo := &stubOrgSpendRepo{rows: []analytics.OrgSpendDecision{
		{
			ID:                "00000000-0000-4000-8000-000000000001",
			OrganizationID:    "org-1",
			RequestID:         "req-1",
			Month:             time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
			Kind:              analytics.OrgSpendDecisionAdmitted,
			BoundUSDMicros:    25_000,
			UnitUSDMicros:     10_000,
			SpentUSDMicros:    100_000,
			ReservedUSDMicros: 10_000,
			LimitUSDMicros:    &limit,
			HeadroomUSDMicros: 890_000,
			CreatedAt:         time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
			ActualCostMicros:  &cost,
		},
	}}
	rec := serveOrgSpendDecisions(t, repo, "organization_id=org-1&start=2026-12-01&end=2026-12-02")
	require.Equal(t, http.StatusOK, rec.Code)

	var body struct {
		Rows []struct {
			Kind                string `json:"kind"`
			Month               string `json:"month"`
			BoundUSDMicros      int64  `json:"bound_usd_micros"`
			UnitUSDMicros       int64  `json:"unit_usd_micros"`
			HeadroomUSDMicros   int64  `json:"headroom_usd_micros"`
			ActualCostUSDMicros *int64 `json:"actual_cost_usd_micros"`
		} `json:"rows"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Rows, 1)
	assert.Equal(t, "admitted", body.Rows[0].Kind)
	assert.Equal(t, "2026-11-01", body.Rows[0].Month)
	assert.Equal(t, int64(25_000), body.Rows[0].BoundUSDMicros)
	assert.Equal(t, int64(10_000), body.Rows[0].UnitUSDMicros,
		"the estimate (bound) is exported distinctly from the reservation (unit)")
	assert.Equal(t, int64(890_000), body.Rows[0].HeadroomUSDMicros)
	require.NotNil(t, body.Rows[0].ActualCostUSDMicros)
	assert.Equal(t, int64(47), *body.Rows[0].ActualCostUSDMicros)
	assert.Equal(t, "org-1", repo.query.OrganizationID)
}

func TestOrgSpendDecisionsHandler_IncludesEndDate(t *testing.T) {
	repo := &stubOrgSpendRepo{}
	// start == end on the same calendar day must still cover that whole day.
	rec := serveOrgSpendDecisions(t, repo, "organization_id=org-1&start=2026-12-01&end=2026-12-01")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC), repo.query.End,
		"the end date is advanced to include the whole requested day")
}

func TestOrgSpendDecisionsHandler_RequiresOrganization(t *testing.T) {
	rec := serveOrgSpendDecisions(t, &stubOrgSpendRepo{}, "start=2026-12-01&end=2026-12-02")
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestOrgSpendDecisionsHandler_RejectsWideWindow(t *testing.T) {
	rec := serveOrgSpendDecisions(t, &stubOrgSpendRepo{}, "organization_id=org-1&start=2026-01-01&end=2026-12-01")
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}
