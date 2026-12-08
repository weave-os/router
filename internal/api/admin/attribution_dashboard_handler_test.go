package admin_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"weave-os/router/internal/api/admin"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/telemetry/turnrecord"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type attributionDashboardRepo struct{ stubTelemetryRepo }

func (attributionDashboardRepo) GetTelemetryDashboardIndividualFacts(context.Context, string, time.Time, time.Time, string) ([]turnrecord.TelemetryIndividualFact, error) {
	return []turnrecord.TelemetryIndividualFact{{PersonID: "key-1", AttributionLabel: "Build"}}, nil
}

func (attributionDashboardRepo) GetTelemetryDashboardDrillDown(context.Context, string, time.Time, time.Time) ([]turnrecord.TelemetryDrillDownRow, error) {
	return []turnrecord.TelemetryDrillDownRow{{PersonID: "key-1", AttributionLabel: "Build", SessionID: "session-1"}}, nil
}

func TestIndividualsAndDrillDownHandlersIncludeAttribution(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	group := engine.Group("/metrics", func(c *gin.Context) {
		c.Set("router_installation", &auth.Installation{ID: "installation"})
	})
	queries := turnrecord.Queries{Repo: attributionDashboardRepo{}}
	group.GET("/individuals", admin.MetricsIndividualsHandler(queries))
	group.GET("/drill-down", admin.MetricsDrillDownHandler(queries))
	for path, field := range map[string]string{"/metrics/individuals": "individuals", "/metrics/drill-down": "people"} {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		var entries []struct {
			ID               string `json:"id"`
			Linked           bool   `json:"linked"`
			AttributionLabel string `json:"attribution_label"`
		}
		require.NoError(t, json.Unmarshal(body[field], &entries))
		require.Len(t, entries, 1)
		require.Equal(t, "key-1", entries[0].ID)
		require.False(t, entries[0].Linked)
		require.Equal(t, "Build", entries[0].AttributionLabel)
	}
}
