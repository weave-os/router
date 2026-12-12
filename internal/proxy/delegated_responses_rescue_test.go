package proxy_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-jose/go-jose/v4"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	openaiapi "weave-os/router/internal/api/openai"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/server/middleware"
)

func TestDelegatedResponsesModelScopeRescue(t *testing.T) {
	const primary = "claude-opus-4-8"
	const allowedRescue = "deepseek/deepseek-v4-pro"
	const otherRescue = "moonshotai/kimi-k2.6"

	for _, tc := range []struct {
		name          string
		allowed       []string
		fallbackDown  bool
		wantCalls     []string
		wantCompleted bool
	}{
		{"scoped", []string{primary, allowedRescue}, false, []string{allowedRescue}, true},
		{"scoped fallback unavailable", []string{primary, allowedRescue}, true, []string{allowedRescue}, false},
		{"legacy", nil, false, []string{otherRescue, allowedRescue}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newRankedRescueFixtureWithUnavailableDeepseek(t, tc.fallbackDown)
			svc, token := newRankedRescueSession(t, tc.allowed)
			engine := gin.New()
			engine.POST(requestcontext.RoutePathResponses, middleware.WithAuth(svc, false),
				openaiapi.ResponsesHandler(fixture.svc, svc, ingress.ErrorVocabulary{
					Classify: proxy.ClassifyDispatchError, TerminalMessage: proxy.TerminalErrorMessage,
				}))
			const body = `{"model":"auto","stream":true,"input":"synthetic task"}`
			ctx := authedCtx("11111111-1111-1111-1111-111111111111")
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, requestcontext.RoutePathResponses, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)

			assert.Equal(t, tc.wantCompleted, strings.Contains(rec.Body.String(), "event: response.completed"), rec.Body.String())
			if tc.wantCompleted {
				assert.Equal(t, allowedRescue, rec.Header().Get(requestcontext.HeaderRouterModel))
			} else if rec.Code < http.StatusBadRequest {
				assert.Contains(t, rec.Body.String(), "event: response.failed")
			} else {
				assert.NotEmpty(t, gjson.Get(rec.Body.String(), "error.message").String())
			}
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			assert.Equal(t, tc.wantCalls, fixture.fireworksModels, "ranked fallback must only send to permitted upstream models")
		})
	}
}

func TestDelegatedResponsesModelScopeRejectsExplicitForce(t *testing.T) {
	fixture := newRankedRescueFixture(t)
	svc, token := newRankedRescueSession(t, []string{"claude-opus-4-8"})
	engine := gin.New()
	engine.POST(requestcontext.RoutePathResponses, middleware.WithAuth(svc, false),
		openaiapi.ResponsesHandler(fixture.svc, svc, ingress.ErrorVocabulary{
			Classify: proxy.ClassifyDispatchError, TerminalMessage: proxy.TerminalErrorMessage,
		}))
	const body = `{"model":"auto","stream":true,"input":"synthetic task","previous_response_id":"resp_synthetic"}`
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, requestcontext.RoutePathResponses, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(requestcontext.ForceModelHeader, "moonshotai/kimi-k2.6")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Equal(t, "delegated_model_rejected", gjson.Get(rec.Body.String(), "error.code").String())
	assert.Equal(t, "invalid_request_error", gjson.Get(rec.Body.String(), "error.type").String())
	assert.Equal(t, "false", rec.Header().Get("x-should-retry"))
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	assert.Empty(t, fixture.fireworksModels)
}

func TestDelegatedResponsesModelScopeRejectsOtherSurfaces(t *testing.T) {
	svc, token := newRankedRescueSession(t, []string{"claude-opus-4-8"})
	router := gin.New()
	router.Use(middleware.WithAuth(svc, false))
	for _, path := range []string{"/v1/messages", "/v1/chat/completions", "/v1/route/responses", "/v1beta/models/:modelAction"} {
		router.POST(path, func(c *gin.Context) { c.Status(http.StatusOK) })
	}
	router.GET(requestcontext.RoutePathResponses, func(c *gin.Context) { c.Status(http.StatusOK) })
	for _, endpoint := range []struct{ method, path string }{
		{http.MethodPost, "/v1/messages"}, {http.MethodPost, "/v1/chat/completions"},
		{http.MethodPost, "/v1/route/responses"}, {http.MethodPost, "/v1beta/models/test:generateContent"},
		{http.MethodGet, requestcontext.RoutePathResponses},
	} {
		t.Run(endpoint.method+" "+endpoint.path, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), endpoint.method, endpoint.path, nil)
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusForbidden, rec.Code)
			assert.Contains(t, rec.Body.String(), "delegated_model_surface_rejected")
		})
	}
}

func newRankedRescueSession(t *testing.T, allowed []string) (*auth.Service, string) {
	t.Helper()
	now := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	jwk, err := jose.JSONWebKey{Key: publicKey}.MarshalJSON()
	require.NoError(t, err)
	_, kid, _, err := auth.ParseSessionIssuerJWK(jwk)
	require.NoError(t, err)
	installation := &auth.Installation{ID: "11111111-1111-1111-1111-111111111111", ExternalID: "22222222-2222-2222-2222-222222222222"}
	issuer := &auth.APIKey{
		ID: "synthetic-issuer", InstallationID: installation.ID, KeyHash: auth.SessionIssuerKeyHash(kid),
		Scope: auth.ScopeSessionIssuer, IssuerPublicKey: publicKey,
	}
	repo := rankedRescueIssuerRepo{key: issuer, installation: installation}
	svc := auth.NewService(rankedRescueInstallationRepo{}, repo, nil, nil, auth.NoOpAPIKeyCache{}, nil, func() time.Time { return now })

	claims := jwt.MapClaims{
		"iss": auth.SessionTokenIssuer, "aud": auth.SessionTokenAudience, "sub": "synthetic-session",
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(), "https://weave.ai/issuer_id": issuer.ID,
	}
	if allowed != nil {
		claims["https://weave.ai/allowed_models"] = allowed
	}
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	token.Header["typ"], token.Header["kid"] = auth.SessionTokenType, kid
	signed, err := token.SignedString(privateKey)
	require.NoError(t, err)
	return svc, auth.SessionTokenPrefix + "_" + signed
}

type rankedRescueIssuerRepo struct {
	auth.APIKeyRepository
	key          *auth.APIKey
	installation *auth.Installation
}

func (r rankedRescueIssuerRepo) GetActiveByHashWithInstallation(_ context.Context, hash string) (*auth.APIKey, *auth.Installation, error) {
	if hash != r.key.KeyHash {
		return nil, nil, sql.ErrNoRows
	}
	return r.key, r.installation, nil
}

func (rankedRescueIssuerRepo) MarkUsed(context.Context, string) (bool, error) { return false, nil }

type rankedRescueInstallationRepo struct{ auth.InstallationRepository }

func (rankedRescueInstallationRepo) MarkFirstRequestServed(context.Context, string) error {
	return nil
}
