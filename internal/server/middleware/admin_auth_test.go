package middleware_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const adminAuthTestToken = "rk_admin_auth_test"

func adminAuthTestService(t *testing.T) *auth.Service {
	t.Helper()
	hash, prefix, suffix := auth.APITokenFingerprint(adminAuthTestToken)
	repo := &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{
		hash: {
			apiKey:       &auth.APIKey{ID: "key-1", KeyHash: hash, KeyPrefix: prefix, KeySuffix: suffix},
			installation: &auth.Installation{ID: "inst-1", ExternalID: "ext-1"},
		},
	}}
	svc := auth.NewService(fakeInstallationRepository{}, repo, nil, nil, auth.NoOpAPIKeyCache{}, nil, func() time.Time {
		return time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
	})
	return svc.WithAdminPassword("operator-password")
}

func serveAdminAuth(t *testing.T, handler gin.HandlerFunc, cookie string) (int, *auth.Installation) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	var installation *auth.Installation
	engine := gin.New()
	engine.GET("/admin/v1/probe", handler, func(c *gin.Context) {
		installation = middleware.InstallationFrom(c)
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/v1/probe", nil)
	req.Header.Set("Authorization", "Bearer "+adminAuthTestToken)
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: auth.AdminSessionCookieName, Value: cookie, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	}
	rr := httptest.NewRecorder()
	engine.ServeHTTP(rr, req)
	return rr.Code, installation
}

func TestWithAdminOnlyRejectsValidRoutingKey(t *testing.T) {
	status, installation := serveAdminAuth(t, middleware.WithAdminOnly(adminAuthTestService(t)), "")

	assert.Equal(t, http.StatusUnauthorized, status, "a leaked rk_ key must not reach admin-only mutations")
	assert.Nil(t, installation)
}

func TestWithAdminOrAuthFallsThroughToBearerOnTamperedCookie(t *testing.T) {
	status, installation := serveAdminAuth(t, middleware.WithAdminOrAuth(adminAuthTestService(t), false), "tampered-session")

	require.Equal(t, http.StatusOK, status)
	require.NotNil(t, installation)
	assert.Equal(t, "inst-1", installation.ID)
}

func serveAdminOnlyRequest(t *testing.T, method string, headers map[string]string) (*httptest.ResponseRecorder, bool) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	svc := adminAuthTestService(t)
	token, _, err := svc.IssueAdminSession()
	require.NoError(t, err)

	handlerCalled := false
	engine := gin.New()
	engine.Handle(method, "/admin/v1/provider-keys", middleware.WithAdminOnly(svc), func(c *gin.Context) {
		handlerCalled = true
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequestWithContext(t.Context(), method, "http://localhost:8080/admin/v1/provider-keys", nil)
	req.AddCookie(&http.Cookie{
		Name:     auth.AdminSessionCookieName,
		Value:    token,
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	engine.ServeHTTP(rr, req)
	return rr, handlerCalled
}

func TestWithAdminOnlyRejectsCrossOriginMutation(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]string
	}{
		{
			name:    "same-site fetch metadata",
			headers: map[string]string{"Sec-Fetch-Site": "same-site"},
		},
		{
			name:    "cross-site fetch metadata",
			headers: map[string]string{"Sec-Fetch-Site": "cross-site"},
		},
		{
			name:    "origin on another port",
			headers: map[string]string{"Origin": "http://localhost:3000"},
		},
		{
			name:    "origin on sibling host",
			headers: map[string]string{"Origin": "http://docs.localhost:8080"},
		},
		{
			name:    "null origin",
			headers: map[string]string{"Origin": "null"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr, called := serveAdminOnlyRequest(t, http.MethodPost, tc.headers)

			assert.Equal(t, http.StatusForbidden, rr.Code)
			assert.False(t, called, "handler must not execute when cross-origin check fails")
			var body map[string]any
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
			assert.Equal(t, "admin_cross_origin_rejected", body["error"])
		})
	}
}

func TestWithAdminOnlyAllowsSameOriginAndNonBrowserMutation(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]string
	}{
		{
			name:    "same-origin fetch metadata",
			headers: map[string]string{"Sec-Fetch-Site": "same-origin"},
		},
		{
			name: "same-origin fetch metadata with dev-proxy origin",
			headers: map[string]string{
				"Sec-Fetch-Site": "same-origin",
				"Origin":         "http://localhost:5173",
			},
		},
		{
			name:    "matching origin header without fetch metadata",
			headers: map[string]string{"Origin": "http://localhost:8080"},
		},
		{
			name:    "non-browser client without origin or fetch metadata",
			headers: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr, called := serveAdminOnlyRequest(t, http.MethodPost, tc.headers)

			assert.Equal(t, http.StatusOK, rr.Code)
			assert.True(t, called)
		})
	}
}

func TestWithAdminOnlyAllowsCrossSiteRead(t *testing.T) {
	rr, called := serveAdminOnlyRequest(t, http.MethodGet, map[string]string{
		"Sec-Fetch-Site": "cross-site",
	})

	assert.Equal(t, http.StatusOK, rr.Code)
	assert.True(t, called)
}
