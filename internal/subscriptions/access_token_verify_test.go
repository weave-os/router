package subscriptions

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"weave-os/router/internal/auth"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerifyCodexAccessTokenResolvesWorkspaceUser(t *testing.T) {
	var bearer string
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/accounts/v1/user-auth-credential/whoami", r.URL.Path)
		bearer = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"email":"dev@example.com","chatgpt_user_id":"user-1","chatgpt_account_id":"workspace-1","chatgpt_plan_type":"team","chatgpt_account_is_fedramp":false}`))
	}))
	defer issuer.Close()
	client := NewOAuthClient(issuer.Client(), issuer.URL+"/oauth/token", "", time.Now)

	identity, err := client.VerifySubscriptionAccessToken(context.Background(), auth.SubscriptionProviderCodex, []byte("codex-access-token"))
	require.NoError(t, err)
	require.Equal(t, "Bearer codex-access-token", bearer)
	require.Equal(t, auth.SubscriptionAccessTokenIdentity{ExternalAccountID: "workspace-1", ProviderUserID: "user-1", DisplayName: "dev@example.com"}, identity)
}

func TestVerifyClaudeAccessTokenResolvesAccount(t *testing.T) {
	profile := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer claude-access-token", r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"account":{"uuid":"11111111-1111-4111-8111-111111111111","email_address":"dev@example.com"},"organization":{"uuid":"22222222-2222-4222-8222-222222222222","organization_type":"claude_team"}}`))
	}))
	defer profile.Close()
	client := NewOAuthClient(profile.Client(), "", "", time.Now)
	client.claudeProfileURL = profile.URL

	identity, err := client.VerifySubscriptionAccessToken(context.Background(), auth.SubscriptionProviderClaude, []byte("claude-access-token"))
	require.NoError(t, err)
	require.Equal(t, "11111111-1111-4111-8111-111111111111:22222222-2222-4222-8222-222222222222", identity.ExternalAccountID)
}

func TestVerifyAccessTokenRejectionIsTerminalAndNamesTheToken(t *testing.T) {
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"bad token codex-access-token"}}`))
	}))
	defer issuer.Close()
	client := NewOAuthClient(issuer.Client(), issuer.URL+"/oauth/token", "", time.Now)

	_, err := client.VerifySubscriptionAccessToken(context.Background(), auth.SubscriptionProviderCodex, []byte("codex-access-token"))
	var rejection *OAuthRefreshError
	require.ErrorAs(t, err, &rejection)
	require.True(t, rejection.Terminal())
	require.Equal(t, accessTokenRejectedReason, rejection.Code)
	require.NotContains(t, err.Error(), "codex-access-token")
}

func TestClaudeLongLivedLoginRequestsInferenceOnlyYearToken(t *testing.T) {
	var exchanged map[string]any
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&exchanged))
		_, _ = w.Write([]byte(`{"access_token":"long-lived","expires_in":31536000,"account":{"uuid":"11111111-1111-4111-8111-111111111111","email_address":"dev@example.com"},"organization":{"uuid":"22222222-2222-4222-8222-222222222222","name":"Acme"}}`))
	}))
	defer tokenServer.Close()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	client := NewOAuthClient(tokenServer.Client(), "", tokenServer.URL, func() time.Time { return now })

	started, err := client.StartLogin(context.Background(), ProviderClaude, LoginOptions{LongLived: true})
	require.NoError(t, err)
	require.Contains(t, started.VerificationURL, "scope=user%3Ainference+user%3Aprofile&")
	require.True(t, started.Pending.LongLived)

	completed, err := client.CompleteLogin(context.Background(), started.Pending, "code#"+started.Pending.State)
	require.NoError(t, err)
	require.EqualValues(t, 31536000, exchanged["expires_in"])
	require.Equal(t, CompletedLogin{
		Provider:             ProviderClaude,
		ExternalAccountID:    "11111111-1111-4111-8111-111111111111:22222222-2222-4222-8222-222222222222",
		DisplayName:          "Acme: dev@example.com",
		AccessToken:          "long-lived",
		AccessTokenExpiresAt: now.Add(365 * 24 * time.Hour),
	}, completed)
}

func TestClaudeLongLivedLoginRejectsAnImplausibleExpiry(t *testing.T) {
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"long-lived","expires_in":9223372036854775807,"account":{"uuid":"11111111-1111-4111-8111-111111111111"},"organization":{"uuid":"22222222-2222-4222-8222-222222222222"}}`))
	}))
	defer tokenServer.Close()
	client := NewOAuthClient(tokenServer.Client(), "", tokenServer.URL, time.Now)

	started, err := client.StartLogin(context.Background(), ProviderClaude, LoginOptions{LongLived: true})
	require.NoError(t, err)
	_, err = client.CompleteLogin(context.Background(), started.Pending, "code#"+started.Pending.State)
	require.Error(t, err)
}
