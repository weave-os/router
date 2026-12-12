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

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tink-crypto/tink-go/v2/aead"
	"github.com/tink-crypto/tink-go/v2/insecurecleartextkeyset"
	"github.com/tink-crypto/tink-go/v2/keyset"

	"weave-os/router/internal/api/admin"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/server/middleware"
	"weave-os/router/internal/subscriptions"
)

const otherSubscriberID = "9b6f3c4e-2f1a-4d8b-9c7e-5a4b3c2d1e0f"

type loginAccountRepo struct {
	internalSubscriptionAccountRepo
	enrolled          *auth.CreateSubscriptionAccountParams
	withoutMembership bool
	withoutRoutingKey bool
}

const (
	testEnrollmentAPIKeyID       = "5d2c1b0a-9e8f-4a7b-8c6d-1e2f3a4b5c6d"
	testEnrollmentInstallationID = "7a6b5c4d-3e2f-4a1b-9c8d-0e1f2a3b4c5d"
)

func (r *loginAccountRepo) SubscriberEnrollmentOwner(_ context.Context, subscriberID string) (auth.SubscriptionOwner, error) {
	if r.withoutMembership {
		return auth.SubscriptionOwner{}, auth.ErrSubscriptionEnrollmentMembershipNotFound
	}
	if r.withoutRoutingKey {
		return auth.SubscriptionOwner{SubscriberID: subscriberID, InstallationID: testEnrollmentInstallationID}, nil
	}
	return auth.SubscriptionOwner{SubscriberID: subscriberID, APIKeyID: testEnrollmentAPIKeyID, InstallationID: testEnrollmentInstallationID}, nil
}

func (r *loginAccountRepo) UpsertSubscriptionAccount(_ context.Context, params auth.CreateSubscriptionAccountParams) (*auth.SubscriptionAccount, auth.SubscriptionUpsertKind, error) {
	r.enrolled = &params
	return &auth.SubscriptionAccount{ID: testAccountID, Provider: params.Provider, ExternalAccountID: params.ExternalAccountID, Enabled: true, State: "unknown", CredentialKind: params.CredentialKind, CredentialExpiresAt: params.CredentialExpiresAt}, auth.SubscriptionUpsertKind(""), nil
}

type fakeLoginFlow struct {
	returnPending      bool
	completionAttempts []subscriptions.PendingLogin
}

func (f *fakeLoginFlow) StartLogin(_ context.Context, provider subscriptions.Provider, options subscriptions.LoginOptions) (subscriptions.StartedLogin, error) {
	return subscriptions.StartedLogin{
		Pending:         subscriptions.PendingLogin{Provider: provider, Verifier: "secret-verifier", State: "state-1", ExpiresAt: time.Now().Add(time.Minute), LongLived: options.LongLived},
		VerificationURL: "https://provider.example/authorize",
	}, nil
}

func (f *fakeLoginFlow) CompleteLogin(_ context.Context, pending subscriptions.PendingLogin, code string) (subscriptions.CompletedLogin, error) {
	f.completionAttempts = append(f.completionAttempts, pending)
	if f.returnPending {
		return subscriptions.CompletedLogin{}, subscriptions.ErrLoginPending
	}
	if pending.LongLived {
		return subscriptions.CompletedLogin{Provider: pending.Provider, ExternalAccountID: "acct:org", DisplayName: "dev@example.com", AccessToken: "at-" + code, AccessTokenExpiresAt: testLongLivedExpiry}, nil
	}
	return subscriptions.CompletedLogin{Provider: pending.Provider, ExternalAccountID: "acct:org", DisplayName: "dev@example.com", RefreshToken: "rt-" + code}, nil
}

var testLongLivedExpiry = time.Now().UTC().AddDate(0, 6, 0).Truncate(time.Second)

type fakeAccessTokenVerifier struct{ verified []string }

func (f *fakeAccessTokenVerifier) VerifySubscriptionAccessToken(_ context.Context, provider auth.SubscriptionProvider, token []byte) (auth.SubscriptionAccessTokenIdentity, error) {
	f.verified = append(f.verified, string(provider)+":"+string(token))
	if string(token) == "rejected-token" {
		return auth.SubscriptionAccessTokenIdentity{}, errors.New("provider rejected the access token")
	}
	return auth.SubscriptionAccessTokenIdentity{ExternalAccountID: "workspace-1", ProviderUserID: "user-1", DisplayName: "dev@example.com"}, nil
}

func loginTestEngine(t *testing.T, repo *loginAccountRepo, flow *fakeLoginFlow) *gin.Engine {
	return loginTestEngineWithVerifier(t, repo, flow, &fakeAccessTokenVerifier{})
}

func loginTestEngineWithVerifier(t *testing.T, repo *loginAccountRepo, flow *fakeLoginFlow, verifier *fakeAccessTokenVerifier) *gin.Engine {
	t.Helper()
	handle, err := keyset.NewHandle(aead.AES256GCMKeyTemplate())
	require.NoError(t, err)
	var buf bytes.Buffer
	require.NoError(t, insecurecleartextkeyset.Write(handle, keyset.NewJSONWriter(&buf)))
	encryptor, err := auth.NewTinkEncryptor(buf.String())
	require.NoError(t, err)
	gin.SetMode(gin.TestMode)
	authSvc := auth.NewService(nil, nil, nil, nil, auth.NoOpAPIKeyCache{}, nil, time.Now).
		WithSubscriptionAccounts(repo).WithEncryptor(encryptor).WithSubscriptionAccessTokenVerifier(verifier)
	engine := gin.New()
	group := engine.Group("/internal/v1", middleware.WithInternalServiceAuth(testInternalScopeConfig(t, internalAccountsToken, testEnrollmentInstallationID)))
	group.POST("/subscription-logins/:subscriberID", admin.InternalStartSubscriptionLoginHandler(authSvc, flow))
	group.POST("/subscription-logins/:subscriberID/complete", admin.InternalCompleteSubscriptionLoginHandler(authSvc, flow))
	group.POST("/subscription-access-tokens/:subscriberID", admin.InternalAddSubscriptionAccessTokenHandler(authSvc))
	return engine
}

func postLogin(t *testing.T, engine *gin.Engine, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	encoded, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, bytes.NewReader(encoded))
	req.Header.Set("X-Weave-Internal-Token", internalAccountsToken)
	req.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	return recorder
}

func startLogin(t *testing.T, engine *gin.Engine) string {
	t.Helper()
	recorder := postLogin(t, engine, "/internal/v1/subscription-logins/"+testSubscriberID, map[string]string{"provider": "claude"})
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.NotContains(t, recorder.Body.String(), "secret-verifier", "PKCE secrets stay sealed")
	var started struct {
		LoginToken      string `json:"login_token"`
		VerificationURL string `json:"verification_url"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &started))
	require.Equal(t, "https://provider.example/authorize", started.VerificationURL)
	return started.LoginToken
}

func TestBrowserLoginEnrollsTheSubscriberThatStartedIt(t *testing.T) {
	repo := &loginAccountRepo{}
	flow := &fakeLoginFlow{}
	engine := loginTestEngine(t, repo, flow)
	token := startLogin(t, engine)

	recorder := postLogin(t, engine, "/internal/v1/subscription-logins/"+testSubscriberID+"/complete", map[string]string{"login_token": token, "code": "code#state-1"})
	require.Equal(t, http.StatusCreated, recorder.Code, recorder.Body.String())
	require.NotNil(t, repo.enrolled)
	require.Equal(t, auth.SubscriptionOwner{SubscriberID: testSubscriberID, APIKeyID: testEnrollmentAPIKeyID, InstallationID: testEnrollmentInstallationID}, repo.enrolled.Owner)
	require.Equal(t, auth.SubscriptionProviderClaude, repo.enrolled.Provider)
	require.Equal(t, "acct:org", repo.enrolled.ExternalAccountID)
	require.NotEqual(t, []byte("rt-code#state-1"), repo.enrolled.RefreshToken, "refresh token is encrypted at rest")
	require.Equal(t, "secret-verifier", flow.completionAttempts[0].Verifier)
}

func TestBrowserLoginTokenCannotCompleteForAnotherSubscriber(t *testing.T) {
	repo := &loginAccountRepo{}
	flow := &fakeLoginFlow{}
	engine := loginTestEngine(t, repo, flow)
	token := startLogin(t, engine)

	recorder := postLogin(t, engine, "/internal/v1/subscription-logins/"+otherSubscriberID+"/complete", map[string]string{"login_token": token, "code": "code#state-1"})
	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.Empty(t, flow.completionAttempts)
	require.Nil(t, repo.enrolled)
}

func TestBrowserLoginReportsPendingUntilApproved(t *testing.T) {
	repo := &loginAccountRepo{}
	flow := &fakeLoginFlow{returnPending: true}
	engine := loginTestEngine(t, repo, flow)
	token := startLogin(t, engine)

	recorder := postLogin(t, engine, "/internal/v1/subscription-logins/"+testSubscriberID+"/complete", map[string]string{"login_token": token})
	require.Equal(t, http.StatusAccepted, recorder.Code)
	require.Nil(t, repo.enrolled)
}

func TestBrowserLoginWithoutMembershipKeepsTheProviderCodeUnspent(t *testing.T) {
	repo := &loginAccountRepo{withoutMembership: true}
	flow := &fakeLoginFlow{}
	engine := loginTestEngine(t, repo, flow)
	token := startLogin(t, engine)

	recorder := postLogin(t, engine, "/internal/v1/subscription-logins/"+testSubscriberID+"/complete", map[string]string{"login_token": token, "code": "code#state-1"})
	require.Equal(t, http.StatusConflict, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), "installation_membership_required")
	require.Empty(t, flow.completionAttempts)
	require.Nil(t, repo.enrolled)
}

func TestBrowserLoginEnrollsAMemberWithoutARoutingKey(t *testing.T) {
	repo := &loginAccountRepo{withoutRoutingKey: true}
	flow := &fakeLoginFlow{}
	engine := loginTestEngine(t, repo, flow)
	token := startLogin(t, engine)

	recorder := postLogin(t, engine, "/internal/v1/subscription-logins/"+testSubscriberID+"/complete", map[string]string{"login_token": token, "code": "code#state-1"})
	require.Equal(t, http.StatusCreated, recorder.Code, recorder.Body.String())
	require.NotNil(t, repo.enrolled)
	require.Equal(t, auth.SubscriptionOwner{SubscriberID: testSubscriberID, InstallationID: testEnrollmentInstallationID}, repo.enrolled.Owner)
}

func TestLongLivedBrowserLoginEnrollsAnExpiringAccessTokenSeat(t *testing.T) {
	repo := &loginAccountRepo{}
	engine := loginTestEngine(t, repo, &fakeLoginFlow{})
	recorder := postLogin(t, engine, "/internal/v1/subscription-logins/"+testSubscriberID, map[string]any{"provider": "claude", "long_lived": true})
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var started struct {
		LoginToken string `json:"login_token"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &started))

	recorder = postLogin(t, engine, "/internal/v1/subscription-logins/"+testSubscriberID+"/complete", map[string]string{"login_token": started.LoginToken, "code": "code#state-1"})
	require.Equal(t, http.StatusCreated, recorder.Code, recorder.Body.String())
	require.Equal(t, auth.SubscriptionCredentialAccessToken, repo.enrolled.CredentialKind)
	require.Equal(t, testLongLivedExpiry, *repo.enrolled.CredentialExpiresAt)
	require.NotContains(t, string(repo.enrolled.RefreshToken), "at-code", "the token is encrypted at rest")
	require.Contains(t, recorder.Body.String(), `"credential_expires_at":"`+testLongLivedExpiry.Format(time.RFC3339)+`"`)
}

func TestCodexAccessTokenEnrollsTheVerifiedWorkspaceUser(t *testing.T) {
	repo := &loginAccountRepo{}
	verifier := &fakeAccessTokenVerifier{}
	engine := loginTestEngineWithVerifier(t, repo, &fakeLoginFlow{}, verifier)

	recorder := postLogin(t, engine, "/internal/v1/subscription-access-tokens/"+testSubscriberID, map[string]string{
		"provider": "codex", "access_token": " codex-access-token ", "expires_at": "2027-03-01T00:00:00Z",
	})
	require.Equal(t, http.StatusCreated, recorder.Code, recorder.Body.String())
	require.Equal(t, []string{"codex:codex-access-token"}, verifier.verified)
	require.Equal(t, auth.SubscriptionOwner{SubscriberID: testSubscriberID, APIKeyID: testEnrollmentAPIKeyID, InstallationID: testEnrollmentInstallationID}, repo.enrolled.Owner)
	require.Equal(t, "workspace-1", repo.enrolled.ExternalAccountID)
	require.Equal(t, "user-1", repo.enrolled.ProviderUserID)
	require.Equal(t, auth.SubscriptionCredentialAccessToken, repo.enrolled.CredentialKind)
	require.Equal(t, time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC), *repo.enrolled.CredentialExpiresAt)
	require.False(t, repo.enrolled.VerifiedSignIn, "a pasted token never moves another member's seat")
	require.NotContains(t, string(repo.enrolled.RefreshToken), "codex-access-token")
	require.NotContains(t, recorder.Body.String(), "codex-access-token")
}

func TestCodexAccessTokenRejectedByProviderIsNotEnrolled(t *testing.T) {
	repo := &loginAccountRepo{}
	engine := loginTestEngine(t, repo, &fakeLoginFlow{})

	recorder := postLogin(t, engine, "/internal/v1/subscription-access-tokens/"+testSubscriberID, map[string]string{"provider": "codex", "access_token": "rejected-token", "expires_at": "2027-03-01T00:00:00Z"})
	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), "subscription_account_rejected")
	require.Nil(t, repo.enrolled)
}

func TestAccessTokenEnrollmentRejectsAnExpiredToken(t *testing.T) {
	repo := &loginAccountRepo{}
	verifier := &fakeAccessTokenVerifier{}
	engine := loginTestEngineWithVerifier(t, repo, &fakeLoginFlow{}, verifier)

	recorder := postLogin(t, engine, "/internal/v1/subscription-access-tokens/"+testSubscriberID, map[string]string{"provider": "codex", "access_token": "codex-access-token", "expires_at": "2020-01-01T00:00:00Z"})
	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	require.Empty(t, verifier.verified)
	require.Nil(t, repo.enrolled)
}

func TestAccessTokenEnrollmentRequiresABoundedExpiry(t *testing.T) {
	for name, request := range map[string]map[string]string{
		"missing expiry":    {"provider": "codex", "access_token": "codex-access-token"},
		"far-future expiry": {"provider": "codex", "access_token": "codex-access-token", "expires_at": "9999-01-01T00:00:00Z"},
	} {
		t.Run(name, func(t *testing.T) {
			repo := &loginAccountRepo{}
			verifier := &fakeAccessTokenVerifier{}
			engine := loginTestEngineWithVerifier(t, repo, &fakeLoginFlow{}, verifier)

			recorder := postLogin(t, engine, "/internal/v1/subscription-access-tokens/"+testSubscriberID, request)
			require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
			require.Empty(t, verifier.verified)
			require.Nil(t, repo.enrolled)
		})
	}
}

func TestLongLivedBrowserLoginIsRejectedForCodex(t *testing.T) {
	engine := loginTestEngine(t, &loginAccountRepo{}, &fakeLoginFlow{})
	recorder := postLogin(t, engine, "/internal/v1/subscription-logins/"+testSubscriberID, map[string]any{"provider": "codex", "long_lived": true})
	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
}
