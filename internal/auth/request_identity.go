package auth

import (
	"context"
	"database/sql"
	"errors"

	"weave-os/router/internal/observability"
)

func (s *Service) ResolveKeyOwnerEmail(ctx context.Context, installationID, credentialSubjectID string) string {
	if s.credentialSubjects == nil || installationID == "" || credentialSubjectID == "" {
		return ""
	}
	cacheKey := "subject-email:" + credentialSubjectID
	if cached, ok := s.userCache.Get(installationID, cacheKey); ok {
		return cached
	}
	email, err := s.credentialSubjects.GetEmailForSubject(ctx, installationID, credentialSubjectID)
	if errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	if err != nil {
		observability.FromContext(ctx).Warn("Failed to resolve key owner email", "installation_id", installationID, "err", err)
		return ""
	}
	if email != "" {
		s.userCache.Set(installationID, cacheKey, email)
	}
	return email
}

func (s *Service) AllowanceSubscriberForRequest(ctx context.Context, key *APIKey, email string) (string, error) {
	if key.CredentialSubjectID != "" {
		return key.CredentialSubjectID, nil
	}
	if s.credentialSubjects == nil || email == "" || key.InstallationID == "" {
		return "", nil
	}
	subscriberID, err := s.credentialSubjects.GetSubscriberForEmail(ctx, key.InstallationID, email)
	if errors.Is(err, sql.ErrNoRows) {
		subscriberID, err = "", nil
	}
	if err != nil {
		return "", err
	}
	return subscriberID, nil
}

func (s *Service) SubscriptionOwnerForRequestUncached(ctx context.Context, key *APIKey) (SubscriptionOwner, error) {
	if key == nil || key.CredentialSubjectID == "" || s.credentialSubjects == nil {
		return SubscriptionOwner{}, ErrPersonalCredentialRequired
	}
	subject, err := s.credentialSubjects.GetCredentialSubject(ctx, key.CredentialSubjectID, key.InstallationID)
	if err != nil {
		return SubscriptionOwner{}, err
	}
	if err := ValidateCredentialSubject(*key, subject); err != nil {
		return SubscriptionOwner{}, err
	}
	return SubscriptionOwnerForKey(key), nil
}
