package subscriptions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/observability"
)

const (
	DefaultClaudeProfileURL = "https://api.anthropic.com/api/oauth/profile"
	codexWhoamiPath         = "/api/accounts/v1/user-auth-credential/whoami"

	accessTokenRejectedReason = "access_token_rejected"
	accessTokenExpiredReason  = "access_token_expired"

	accessTokenReverifyEvery = time.Hour
	accessTokenExpiryWarning = 7 * 24 * time.Hour

	poolLeaseAccessTokenMargin = time.Minute
)

type accessTokenExpiredError struct{}

func (accessTokenExpiredError) Error() string  { return "subscription access token has expired" }
func (accessTokenExpiredError) Terminal() bool { return true }

func (c *OAuthClient) VerifySubscriptionAccessToken(ctx context.Context, provider auth.SubscriptionProvider, token []byte) (auth.SubscriptionAccessTokenIdentity, error) {
	if deadline, ok := ctx.Deadline(); !ok || deadline.After(c.now().Add(RefreshHTTPTimeout)) {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, RefreshHTTPTimeout)
		defer cancel()
	}
	switch provider {
	case auth.SubscriptionProviderCodex:
		var whoami struct {
			Email            string `json:"email"`
			ChatGPTUserID    string `json:"chatgpt_user_id"`
			ChatGPTAccountID string `json:"chatgpt_account_id"`
		}
		if err := c.getAccessTokenIdentity(ctx, ProviderCodex, c.codexIssuer()+codexWhoamiPath, token, &whoami); err != nil {
			return auth.SubscriptionAccessTokenIdentity{}, err
		}
		if whoami.ChatGPTAccountID == "" || whoami.ChatGPTUserID == "" {
			return auth.SubscriptionAccessTokenIdentity{}, errors.New("codex access token identity omitted the workspace user")
		}
		return auth.SubscriptionAccessTokenIdentity{ExternalAccountID: whoami.ChatGPTAccountID, ProviderUserID: whoami.ChatGPTUserID, DisplayName: whoami.Email}, nil
	case auth.SubscriptionProviderClaude:
		var profile struct {
			Account struct {
				UUID  string `json:"uuid"`
				Email string `json:"email_address"`
			} `json:"account"`
			Organization struct {
				UUID string `json:"uuid"`
			} `json:"organization"`
		}
		if err := c.getAccessTokenIdentity(ctx, ProviderClaude, c.claudeProfileURL, token, &profile); err != nil {
			return auth.SubscriptionAccessTokenIdentity{}, err
		}
		externalID := ClaudeExternalAccountID(profile.Account.UUID, profile.Organization.UUID)
		if externalID == "" {
			return auth.SubscriptionAccessTokenIdentity{}, errors.New("claude access token profile omitted the account")
		}
		return auth.SubscriptionAccessTokenIdentity{ExternalAccountID: externalID, DisplayName: profile.Account.Email}, nil
	default:
		return auth.SubscriptionAccessTokenIdentity{}, ErrProviderMismatch
	}
}

func (c *OAuthClient) getAccessTokenIdentity(ctx context.Context, provider Provider, endpoint string, token []byte, response any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+string(token))
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", tokenUserAgent)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return &OAuthRefreshError{Provider: provider, Status: resp.StatusCode, Code: accessTokenRejectedReason,
			RequestID: omitOAuthCredentialEcho(oauthProviderRequestID(resp.Header), []string{string(token)})}
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s access token identity returned status %d", provider, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxTokenResponseBytes)).Decode(response)
}

func (r *Runtime) WithAccessTokenVerifier(verifier auth.SubscriptionAccessTokenVerifier) *Runtime {
	r.accessTokenVerifier = verifier
	return r
}

func (r *Runtime) reverifyAccessToken(ctx context.Context, account Account, credentials auth.SubscriptionCredentials) (RefreshedToken, error) {
	now := r.clock()
	expiresAt := credentials.CredentialExpiresAt
	if !accessTokenLeasable(expiresAt, now) {
		return RefreshedToken{}, accessTokenExpiredError{}
	}
	if r.accessTokenVerifier == nil {
		return RefreshedToken{}, errors.New("subscription access token verification is not configured")
	}
	identity, err := r.accessTokenVerifier.VerifySubscriptionAccessToken(ctx, auth.SubscriptionProvider(account.Provider), credentials.RefreshToken)
	if err != nil {
		return RefreshedToken{}, err
	}
	if identity.ExternalAccountID != credentials.ExternalAccountID {
		return RefreshedToken{}, &providerAccountMismatchError{}
	}
	now = r.clock()
	if !accessTokenLeasable(expiresAt, now) {
		return RefreshedToken{}, accessTokenExpiredError{}
	}
	token := string(credentials.RefreshToken)
	refreshed := RefreshedToken{AccessToken: token, RefreshToken: token, ExpiresAt: now.Add(accessTokenReverifyEvery)}
	if account.Provider == ProviderCodex {
		refreshed.AccountID, refreshed.UserID = identity.ExternalAccountID, identity.ProviderUserID
	}
	if expiresAt.Before(refreshed.ExpiresAt) {
		refreshed.ExpiresAt = *expiresAt
	}
	if expiresAt.Sub(now) <= accessTokenExpiryWarning {
		observability.FromContext(ctx).Warn("Subscription access token expires soon; the seat owner must replace it",
			"account_id", account.ID, "provider", account.Provider, "credential_expires_at", *expiresAt,
			"days_remaining", int(expiresAt.Sub(now).Hours()/24))
	}
	return refreshed, nil
}

func accessTokenSeatRetired(err error) bool {
	var rejection *OAuthRefreshError
	var mismatch *providerAccountMismatchError
	return errors.As(err, &accessTokenExpiredError{}) || errors.As(err, &mismatch) ||
		errors.As(err, &rejection) && rejection.Code == accessTokenRejectedReason
}

func accessTokenLeasable(expiresAt *time.Time, now time.Time) bool {
	return expiresAt != nil && expiresAt.After(now.Add(poolLeaseAccessTokenMargin))
}
