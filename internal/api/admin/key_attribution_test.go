package admin_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"weave-os/router/internal/api/admin"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type attributionKeyRepository struct{ fakeAPIKeyRepository }

func (r *attributionKeyRepository) UpdateAttribution(ctx context.Context, installationID, id string, value auth.APIKeyAttribution) (*auth.APIKey, auth.APIKeyAttribution, error) {
	keys, _ := r.ListForInstallation(ctx, installationID)
	for _, key := range keys {
		if key.ID == id && key.Scope == auth.ScopeRouting {
			previous := auth.APIKeyAttribution{Kind: key.AttributionKind, Label: key.AttributionLabel}
			key.AttributionKind, key.AttributionLabel = value.Kind, value.Label
			return key, previous, nil
		}
	}
	return nil, auth.APIKeyAttribution{}, auth.ErrAPIKeyNotFound
}

func TestSetAPIKeyAttributionHandler(t *testing.T) {
	repo := &attributionKeyRepository{}
	svc := newAuthServiceForKeyTests(repo, nil).WithAdminPassword("synthetic-admin-password")
	issue := func(installation string, scope auth.APIKeyScope) string {
		key, _, err := svc.IssueScopedAPIKey(t.Context(), installation, scope, nil, nil)
		require.NoError(t, err)
		return key.ID
	}
	routing := issue(testInstallationID, auth.ScopeRouting)
	analytics := issue(testInstallationID, auth.ScopeAnalyticsRead)
	foreign := issue("other-inst", auth.ScopeRouting)
	revoked := issue(testInstallationID, auth.ScopeRouting)
	require.NoError(t, svc.DeleteAPIKey(t.Context(), testInstallationID, revoked))

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	mgmt := engine.Group("/admin/v1", middleware.WithTimeout(time.Second), middleware.WithAdminOnly(svc), func(c *gin.Context) {
		c.Set("router_installation", &auth.Installation{ID: testInstallationID})
	})
	mgmt.PUT("/keys/:id/attribution", admin.SetAPIKeyAttributionHandler(svc))
	token, _, err := svc.IssueAdminSession()
	require.NoError(t, err)
	put := func(id, body string, authenticated bool) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/admin/v1/keys/"+id+"/attribution", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if authenticated {
			req.AddCookie(&http.Cookie{Name: auth.AdminSessionCookieName, Value: token})
		}
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}
	for range 2 {
		rec := put(routing, `{"kind":"pipeline","label":" Build "}`, true)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), `"attribution_kind":"pipeline"`)
		assert.Contains(t, rec.Body.String(), `"attribution_label":"Build"`)
	}
	for _, body := range []string{"{", `{"kind":"team","label":"Build"}`, `{"kind":"person","label":"Build"}`, `{"kind":"project","label":" "}`} {
		assert.Equal(t, http.StatusBadRequest, put(routing, body, true).Code, body)
	}
	for _, id := range []string{"missing", revoked, analytics, foreign} {
		assert.Equal(t, http.StatusNotFound, put(id, `{"kind":"person"}`, true).Code, id)
	}
	assert.Equal(t, http.StatusUnauthorized, put(routing, `{"kind":"person"}`, false).Code)
}
