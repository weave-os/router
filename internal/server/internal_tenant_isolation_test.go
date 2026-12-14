package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"weave-os/router/internal/analytics"
	"weave-os/router/internal/api/admin"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/internalauth"
	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/server"
	"weave-os/router/internal/server/middleware"
	"weave-os/router/internal/subscriptions"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	tenantAInstallationID = "11111111-1111-1111-1111-111111111111"
	tenantBInstallationID = "22222222-2222-2222-2222-222222222222"
	tenantASubscriberID   = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	tenantBSubscriberID   = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	tenantAOrganization   = "org-tenant-a"
	tenantBOrganization   = "org-tenant-b"
	tenantAToken          = "tenant-a-regression-token-0123456789"
	tenantBToken          = "tenant-b-regression-token-0123456789"
	adminRegressionToken  = "deployment-admin-regression-token-0123456789"
)

type recordingInstallationRepo struct {
	auth.InstallationRepository
	updates []string
}

func (r *recordingInstallationRepo) UpdateRouteRequestsPerMinute(_ context.Context, installationID string, _ *int) error {
	r.updates = append(r.updates, installationID)
	return nil
}

type stubSubscriptionAccounts struct {
	auth.SubscriptionAccountRepository
}

func (stubSubscriptionAccounts) SubscriberEnrollmentOwner(_ context.Context, subscriberID string) (auth.SubscriptionOwner, error) {
	return auth.SubscriptionOwner{SubscriberID: subscriberID, InstallationID: tenantAInstallationID}, nil
}

type stubLoginFlow struct{ admin.SubscriptionLoginFlow }

type stubRefresher struct{}

func (stubRefresher) RefreshAccount(context.Context, auth.SubscriptionOwner, string) (subscriptions.AccountRefreshResult, error) {
	return subscriptions.AccountRefreshResult{}, nil
}

func tenantIsolationEngine(t *testing.T) (*gin.Engine, *recordingInstallationRepo) {
	t.Helper()
	tokenA, _ := json.Marshal(tenantAToken)
	tokenB, _ := json.Marshal(tenantBToken)
	tokenAdmin, _ := json.Marshal(adminRegressionToken)
	raw := `{"scoped":[` +
		`{"name":"tenant-a","token":` + string(tokenA) + `,"installation_id":"` + tenantAInstallationID + `","subscriber_id":"` + tenantASubscriberID + `","organization_id":"` + tenantAOrganization + `"}` +
		`,{"name":"tenant-b","token":` + string(tokenB) + `,"installation_id":"` + tenantBInstallationID + `","subscriber_id":"` + tenantBSubscriberID + `","organization_id":"` + tenantBOrganization + `"}` +
		`],"admin":[{"name":"admin","token":` + string(tokenAdmin) + `}]}`
	cfg, err := internalauth.Parse(raw, "", "", "")
	require.NoError(t, err)
	repo := &recordingInstallationRepo{}
	authSvc := auth.NewService(repo, nil, nil, nil, auth.NoOpAPIKeyCache{}, nil, time.Now).
		WithSubscriptionAccounts(stubSubscriptionAccounts{})
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	server.RegisterWithFeatures(engine, authSvc, server.Services{}, nil, server.DeploymentModeManaged,
		nil, nil, nil, nil, server.Features{
			InternalAuth:        cfg,
			SubscriptionRefresh: stubRefresher{},
			SubscriptionLogins:  stubLoginFlow{},
			TestPlans:           &policyregistry.TestPlanTools{},
			UsageAnalytics:      analytics.NewUsageService(emptyUsageRepo{}, nil),
		})
	return engine, repo
}

func internalRequest(t *testing.T, engine *gin.Engine, token, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewBufferString(body))
	if token != "" {
		req.Header.Set("X-Weave-Internal-Token", token)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestInternalEndpointsRejectCrossTenantAccess(t *testing.T) {
	engine, repo := tenantIsolationEngine(t)
	accountID := "33333333-3333-3333-3333-333333333333"
	for name, tc := range map[string]struct {
		method, path, body string
	}{
		"route rate limit update":   {http.MethodPut, "/internal/v1/installations/" + tenantBInstallationID + "/route-rate-limit", `{"requests_per_minute":100}`},
		"session issuer register":   {http.MethodPost, "/internal/v1/session-issuers", `{"installation_id":"` + tenantBInstallationID + `","public_jwk":{}}`},
		"session issuer revoke":     {http.MethodDelete, "/internal/v1/session-issuers/" + tenantBInstallationID + "/kid-1", ""},
		"provider key discovery":    {http.MethodPost, "/internal/v1/provider-keys/models", `{"installation_id":"` + tenantBInstallationID + `","key_id":"key-1"}`},
		"escalation sessions read":  {http.MethodGet, "/internal/v1/escalation/sessions?installation_id=" + tenantBInstallationID, ""},
		"escalation all-tenants":    {http.MethodGet, "/internal/v1/escalation/sessions", ""},
		"escalation session detail": {http.MethodGet, "/internal/v1/escalation/sessions/scope-1?installation_id=" + tenantBInstallationID, ""},
		"escalation config read":    {http.MethodGet, "/internal/v1/escalation/config/" + tenantBInstallationID, ""},
		"escalation config update":  {http.MethodPut, "/internal/v1/escalation/config/" + tenantBInstallationID, `{}`},
		"subscription list":         {http.MethodGet, "/internal/v1/subscription-accounts/" + tenantBSubscriberID, ""},
		"subscription update":       {http.MethodPatch, "/internal/v1/subscription-accounts/" + tenantBSubscriberID + "/" + accountID, `{"enabled":false}`},
		"subscription delete":       {http.MethodDelete, "/internal/v1/subscription-accounts/" + tenantBSubscriberID + "/" + accountID, ""},
		"subscription refresh":      {http.MethodPost, "/internal/v1/subscription-accounts/" + tenantBSubscriberID + "/" + accountID + "/refresh", ""},
		"subscription login":        {http.MethodPost, "/internal/v1/subscription-logins/" + tenantBSubscriberID, `{}`},
		"access token enrollment":   {http.MethodPost, "/internal/v1/subscription-access-tokens/" + tenantBSubscriberID, `{}`},
		"analytics usage":           {http.MethodGet, "/internal/v1/analytics/usage?organization_id=" + tenantBOrganization + "&start=2026-11-01&end=2026-11-30", ""},
		"gateway issuer list":       {http.MethodGet, "/internal/v1/upstream-gateway-issuers", ""},
		"gateway issuer upsert":     {http.MethodPut, "/internal/v1/upstream-gateway-issuers", `{"issuer":"issuer-1"}`},
		"test plan identities":      {http.MethodGet, "/internal/v1/test-plans/identities", ""},
		"inference policies":        {http.MethodGet, "/internal/v1/inference-policies", ""},
	} {
		t.Run(name, func(t *testing.T) {
			rec := internalRequest(t, engine, tenantAToken, tc.method, tc.path, tc.body)
			assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			assert.NotContains(t, rec.Body.String(), tenantBInstallationID)
			assert.NotContains(t, rec.Body.String(), tenantBSubscriberID)
			assert.NotContains(t, rec.Body.String(), tenantBOrganization)
		})
	}
	assert.Empty(t, repo.updates, "a cross-tenant mutation must never reach the repository")
}

func TestInternalEndpointsAllowSameTenantAndAdminOperations(t *testing.T) {
	engine, repo := tenantIsolationEngine(t)
	rec := internalRequest(t, engine, tenantAToken, http.MethodPut,
		"/internal/v1/installations/"+tenantAInstallationID+"/route-rate-limit", `{"requests_per_minute":100}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, []string{tenantAInstallationID}, repo.updates)

	rec = internalRequest(t, engine, tenantAToken, http.MethodGet,
		"/internal/v1/analytics/usage?organization_id="+tenantAOrganization+"&start=2026-11-01&end=2026-11-30", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = internalRequest(t, engine, adminRegressionToken, http.MethodGet,
		"/internal/v1/analytics/usage?organization_id="+tenantBOrganization+"&start=2026-11-01&end=2026-11-30", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestInternalEndpointsRejectMissingOrInvalidCredentials(t *testing.T) {
	engine, repo := tenantIsolationEngine(t)
	path := "/internal/v1/installations/" + tenantBInstallationID + "/route-rate-limit"
	for _, token := range []string{"", "wrong-token", tenantAToken + "x"} {
		rec := internalRequest(t, engine, token, http.MethodPut, path, `{"requests_per_minute":100}`)
		assert.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
	}
	assert.Empty(t, repo.updates)
}

type foreignInstallationSubscriptions struct {
	auth.SubscriptionAccountRepository
}

func (foreignInstallationSubscriptions) SubscriberEnrollmentOwner(_ context.Context, subscriberID string) (auth.SubscriptionOwner, error) {
	return auth.SubscriptionOwner{SubscriberID: subscriberID, InstallationID: tenantBInstallationID}, nil
}

func TestInternalSubscriptionScopeRejectsForeignInstallation(t *testing.T) {
	encodedToken, err := json.Marshal(tenantAToken)
	require.NoError(t, err)
	raw := `{"scoped":[{"name":"tenant-a","token":` + string(encodedToken) + `,"installation_id":"` + tenantAInstallationID + `","subscriber_id":"` + tenantASubscriberID + `"}]}`
	cfg, err := internalauth.Parse(raw, "", "", "")
	require.NoError(t, err)
	svc := auth.NewService(nil, nil, nil, nil, auth.NoOpAPIKeyCache{}, nil, time.Now).
		WithSubscriptionAccounts(foreignInstallationSubscriptions{})
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET("/internal/v1/subscription-accounts/:subscriberID",
		middleware.WithInternalServiceAuth(cfg),
		middleware.RequireInternalSubscriptionScope(svc),
		func(c *gin.Context) { c.Status(http.StatusOK) })
	rec := internalRequest(t, engine, tenantAToken, http.MethodGet, "/internal/v1/subscription-accounts/"+tenantASubscriberID, "")
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}
