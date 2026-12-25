package auth

import (
	"context"
	"errors"
)

type subscriptionEnrollmentVerifiers struct {
	codex       CodexEnrollmentVerifier
	accessToken SubscriptionAccessTokenVerifier
}

func (s *Service) WithCodexEnrollmentVerifier(verifier CodexEnrollmentVerifier) *Service {
	s.enrollmentVerifiers.codex = verifier
	return s
}

func (s *Service) WithSubscriptionAccessTokenVerifier(verifier SubscriptionAccessTokenVerifier) *Service {
	s.enrollmentVerifiers.accessToken = verifier
	return s
}

func (s *Service) verifySubscriptionEnrollment(ctx context.Context, params CreateSubscriptionAccountParams) (CreateSubscriptionAccountParams, error) {
	if params.CredentialKind == "" {
		params.CredentialKind = SubscriptionCredentialOAuth
	}
	if params.CredentialKind != SubscriptionCredentialOAuth && params.CredentialKind != SubscriptionCredentialAccessToken {
		return params, errors.New("unsupported subscription credential kind")
	}
	if params.CredentialExpiresAt != nil && !params.CredentialExpiresAt.After(s.now()) {
		return params, ErrSubscriptionCredentialExpired
	}
	if params.CredentialKind == SubscriptionCredentialAccessToken &&
		(params.CredentialExpiresAt == nil || params.CredentialExpiresAt.After(s.now().AddDate(1, 0, 0))) {
		return params, errors.New("subscription access token requires an expiry within one year")
	}
	params.ProviderUserID = ""
	switch {
	case params.CredentialKind == SubscriptionCredentialAccessToken:
		return s.verifyAccessToken(ctx, params)
	case params.Provider == SubscriptionProviderCodex:
		return s.verifyCodexRefreshToken(ctx, params)
	case params.Provider == SubscriptionProviderClaude && !params.VerifiedSignIn:
		return params, errors.New("claude subscription refresh tokens enroll only through verified sign-in")
	default:
		return params, nil
	}
}

func (s *Service) verifyAccessToken(ctx context.Context, params CreateSubscriptionAccountParams) (CreateSubscriptionAccountParams, error) {
	if s.enrollmentVerifiers.accessToken == nil {
		return params, errors.New("subscription access token verification is unavailable")
	}
	identity, err := s.enrollmentVerifiers.accessToken.VerifySubscriptionAccessToken(ctx, params.Provider, params.RefreshToken)
	if err != nil {
		return params, err
	}
	if identity.ExternalAccountID == "" || (params.Provider == SubscriptionProviderCodex && identity.ProviderUserID == "") {
		return params, errors.New("subscription access token omitted verified account identity")
	}
	params.ExternalAccountID, params.ProviderUserID = identity.ExternalAccountID, identity.ProviderUserID
	if params.DisplayName == "" {
		params.DisplayName = identity.DisplayName
	}
	return params, nil
}

func (s *Service) verifyCodexRefreshToken(ctx context.Context, params CreateSubscriptionAccountParams) (CreateSubscriptionAccountParams, error) {
	if s.enrollmentVerifiers.codex == nil {
		return params, errors.New("codex enrollment identity verification is unavailable")
	}
	verified, err := s.enrollmentVerifiers.codex.VerifyCodexEnrollment(ctx, params.ExternalAccountID, params.RefreshToken)
	if err != nil {
		return params, err
	}
	if verified.ProviderUserID == "" || len(verified.RefreshToken) == 0 {
		return params, errors.New("codex enrollment omitted verified provider user identity")
	}
	params.ProviderUserID, params.RefreshToken = verified.ProviderUserID, verified.RefreshToken
	return params, nil
}
