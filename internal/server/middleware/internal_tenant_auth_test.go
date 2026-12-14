package middleware_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/internalauth"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	tenantAInstallation = "11111111-1111-1111-1111-111111111111"
	tenantBInstallation = "22222222-2222-2222-2222-222222222222"
	tenantASubscriber   = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	tenantBSubscriber   = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	tenantAOrg          = "org-tenant-a"
	tenantBOrg          = "org-tenant-b"
	tenantAToken        = "tenant-a-internal-token-0123456789"
	tenantBToken        = "tenant-b-internal-token-0123456789"
	adminToken          = "deployment-admin-internal-token-0123456789"
	legacyToken         = "legacy-shared-internal-token-0123456789"
)

func testInternalConfig(t *testing.T) internalauth.Config {
	t.Helper()
	tokenA, _ := json.Marshal(tenantAToken)
	tokenB, _ := json.Marshal(tenantBToken)
	tokenAdmin, _ := json.Marshal(adminToken)
	raw := `{"scoped":[` +
		`{"name":"tenant-a","token":` + string(tokenA) + `,"installation_id":"` + tenantAInstallation + `","subscriber_id":"` + tenantASubscriber + `","organization_id":"` + tenantAOrg + `"}` +
		`,{"name":"tenant-b","token":` + string(tokenB) + `,"installation_id":"` + tenantBInstallation + `","subscriber_id":"` + tenantBSubscriber + `","organization_id":"` + tenantBOrg + `"}` +
		`],"admin":[{"name":"control-plane","token":` + string(tokenAdmin) + `}]}`
	cfg, err := internalauth.Parse(raw, "", "", "")
	require.NoError(t, err)
	return cfg
}

func internalAuthEngine(cfg internalauth.Config, middlewareChain ...gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	handlers := append([]gin.HandlerFunc{middleware.WithInternalServiceAuth(cfg)}, middlewareChain...)
	handlers = append(handlers, func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"installation_id": c.Param("installationID"),
			"subscriber_id":   c.Param("subscriberID"),
			"query_install":   c.Query("installation_id"),
			"query_org":       c.Query("organization_id"),
		})
	})
	engine.GET("/internal/v1/escalation/sessions", handlers...)
	engine.PUT("/internal/v1/installations/:installationID/route-rate-limit", handlers...)
	engine.GET("/internal/v1/subscription-accounts/:subscriberID", handlers...)
	engine.POST("/internal/v1/session-issuers", handlers...)
	engine.GET("/internal/v1/analytics/usage", handlers...)
	return engine
}

func request(t *testing.T, engine *gin.Engine, token, method, path, body string, extra map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewBufferString(body))
	if token != "" {
		req.Header.Set("X-Weave-Internal-Token", token)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestInternalAuthConfigTwoTenantsAndAdmin(t *testing.T) {
	cfg := testInternalConfig(t)
	for _, tc := range []struct {
		token, name string
		admin       bool
		install     string
	}{
		{tenantAToken, "tenant-a", false, tenantAInstallation},
		{tenantBToken, "tenant-b", false, tenantBInstallation},
		{adminToken, "control-plane", true, ""},
	} {
		caller, ok := cfg.Authenticate(tc.token)
		require.True(t, ok, tc.token)
		assert.Equal(t, tc.name, caller.Name)
		assert.Equal(t, tc.admin, caller.Scope.Admin)
		assert.Equal(t, tc.install, caller.Scope.InstallationID)
	}
	_, ok := cfg.Authenticate("not-a-token")
	assert.False(t, ok)
	_, ok = cfg.Authenticate("")
	assert.False(t, ok)
}

func TestInternalAuthConfigFailsClosedOnLegacyWithoutScope(t *testing.T) {
	_, err := internalauth.Parse("", "", legacyToken, "")
	require.Error(t, err, "a legacy shared token must not grant unrestricted tenant access")
}

func TestInternalAuthConfigBindsLegacyTokenToInstallation(t *testing.T) {
	cfg, err := internalauth.Parse("", "", legacyToken, tenantAInstallation)
	require.NoError(t, err)
	caller, ok := cfg.Authenticate(legacyToken)
	require.True(t, ok)
	assert.Equal(t, tenantAInstallation, caller.Scope.InstallationID)
	assert.False(t, caller.Scope.Admin)
}

func TestInternalAuthRejectsMissingAndInvalidCredentials(t *testing.T) {
	engine := internalAuthEngine(testInternalConfig(t), middleware.RequireInternalAdmin())
	for _, token := range []string{"", "invalid", tenantAToken} {
		rec := request(t, engine, token, http.MethodGet, "/internal/v1/escalation/sessions", "", nil)
		assert.NotEqual(t, http.StatusOK, rec.Code, "token %q", token)
		assert.NotContains(t, rec.Body.String(), tenantBInstallation)
		assert.NotContains(t, rec.Body.String(), tenantBToken)
	}
}

func TestInternalTenantScopeInstallationPath(t *testing.T) {
	engine := internalAuthEngine(testInternalConfig(t), middleware.RequireInternalTenant(internalauth.InstallationParam("installationID")))
	path := "/internal/v1/installations/"
	rec := request(t, engine, tenantAToken, http.MethodPut, path+tenantAInstallation+"/route-rate-limit", `{"requests_per_minute":10}`, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = request(t, engine, tenantAToken, http.MethodPut, path+tenantBInstallation+"/route-rate-limit", `{"requests_per_minute":10}`, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), tenantBInstallation)
}

func TestInternalTenantScopeInstallationBody(t *testing.T) {
	engine := internalAuthEngine(testInternalConfig(t), middleware.RequireInternalTenant(internalauth.InstallationJSON("installation_id")))
	rec := request(t, engine, tenantAToken, http.MethodPost, "/internal/v1/session-issuers", `{"installation_id":"`+tenantAInstallation+`","key_id":"k"}`, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = request(t, engine, tenantAToken, http.MethodPost, "/internal/v1/session-issuers", `{"installation_id":"`+tenantBInstallation+`","key_id":"k"}`, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), tenantBInstallation)
}

func TestInternalTenantScopeInstallationQueryAndAllTenantsMode(t *testing.T) {
	engine := internalAuthEngine(testInternalConfig(t), middleware.RequireInternalTenant(internalauth.InstallationQuery("installation_id")))
	rec := request(t, engine, tenantAToken, http.MethodGet, "/internal/v1/escalation/sessions?installation_id="+tenantAInstallation, "", nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = request(t, engine, tenantAToken, http.MethodGet, "/internal/v1/escalation/sessions?installation_id="+tenantBInstallation, "", nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	// Tenant-scoped credentials cannot enter an all-installations read mode.
	rec = request(t, engine, tenantAToken, http.MethodGet, "/internal/v1/escalation/sessions", "", nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

func TestInternalTenantScopeSubscriberAndOrganization(t *testing.T) {
	subEngine := internalAuthEngine(testInternalConfig(t), middleware.RequireInternalTenant(internalauth.SubscriberParam("subscriberID")))
	rec := request(t, subEngine, tenantAToken, http.MethodGet, "/internal/v1/subscription-accounts/"+tenantASubscriber, "", nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = request(t, subEngine, tenantAToken, http.MethodGet, "/internal/v1/subscription-accounts/"+tenantBSubscriber, "", nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	orgEngine := internalAuthEngine(testInternalConfig(t), middleware.RequireInternalTenant(internalauth.OrganizationQuery("organization_id")))
	rec = request(t, orgEngine, tenantAToken, http.MethodGet, "/internal/v1/analytics/usage?organization_id="+tenantAOrg, "", nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = request(t, orgEngine, tenantAToken, http.MethodGet, "/internal/v1/analytics/usage?organization_id="+tenantBOrg, "", nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

func TestInternalAdminCannotBeForgedByRequestFields(t *testing.T) {
	engine := internalAuthEngine(testInternalConfig(t), middleware.RequireInternalAdmin())
	for _, path := range []string{
		"/internal/v1/escalation/sessions?installation_id=" + tenantBInstallation,
		"/internal/v1/escalation/sessions?admin=true",
	} {
		rec := request(t, engine, tenantAToken, http.MethodGet, path, "", map[string]string{
			"X-Weave-Internal-Scope":  "admin",
			"X-Weave-Installation-ID": tenantBInstallation,
		})
		assert.Equal(t, http.StatusForbidden, rec.Code, path)
	}
	rec := request(t, engine, adminToken, http.MethodGet, "/internal/v1/escalation/sessions?installation_id="+tenantBInstallation, "", nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestInternalTenantScopeMissingContextFailsClosed(t *testing.T) {
	// A handler registered without the authentication middleware must not be
	// treated as authorized when an authorization middleware is present.
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET("/probe", middleware.RequireInternalTenant(internalauth.InstallationParam("installationID")), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/probe", nil))
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestInternalTenantScopeCanonicalizesUUIDForms(t *testing.T) {
	engine := internalAuthEngine(testInternalConfig(t), middleware.RequireInternalTenant(internalauth.InstallationParam("installationID")))
	path := "/internal/v1/installations/"
	for name, id := range map[string]string{
		"uppercase":  strings.ToUpper(tenantAInstallation),
		"hyphenless": strings.ReplaceAll(tenantAInstallation, "-", ""),
		"urn":        "urn:uuid:" + tenantAInstallation,
	} {
		t.Run(name, func(t *testing.T) {
			rec := request(t, engine, tenantAToken, http.MethodPut, path+id+"/route-rate-limit", `{"requests_per_minute":10}`, nil)
			assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		})
	}
	rec := request(t, engine, tenantAToken, http.MethodPut, path+strings.ToUpper(tenantBInstallation)+"/route-rate-limit", `{"requests_per_minute":10}`, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

func TestInternalTenantScopeRejectsCaseFoldedDuplicateJSONKeys(t *testing.T) {
	engine := internalAuthEngine(testInternalConfig(t), middleware.RequireInternalTenant(internalauth.InstallationJSON("installation_id")))
	body := `{"installation_id":"` + tenantAInstallation + `","INSTALLATION_ID":"` + tenantBInstallation + `"}`
	rec := request(t, engine, tenantAToken, http.MethodPost, "/internal/v1/session-issuers", body, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

func TestInternalTenantScopeRejectsOversizedBody(t *testing.T) {
	engine := internalAuthEngine(testInternalConfig(t), middleware.RequireInternalTenant(internalauth.InstallationJSON("installation_id")))
	body := `{"installation_id":"` + tenantAInstallation + `","padding":"` + strings.Repeat("x", 1<<20) + `"}`
	rec := request(t, engine, tenantAToken, http.MethodPost, "/internal/v1/session-issuers", body, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

func TestInternalTenantScopeRejectsExactDuplicateJSONKeys(t *testing.T) {
	engine := internalAuthEngine(testInternalConfig(t), middleware.RequireInternalTenant(internalauth.InstallationJSON("installation_id")))
	body := `{"installation_id":"` + tenantAInstallation + `","installation_id":"` + tenantAInstallation + `"}`
	rec := request(t, engine, tenantAToken, http.MethodPost, "/internal/v1/session-issuers", body, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}
