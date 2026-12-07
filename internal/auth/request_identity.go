package auth

import (
	"context"
	"database/sql"
	"errors"
)

type RequestIdentityRepository interface {
	GetSubscriberForEmail(ctx context.Context, installationID, email string) (string, error)
}

func (s *Service) WithRequestIdentities(repo RequestIdentityRepository) *Service {
	s.requestIdentities = repo
	return s
}

func (s *Service) AllowanceSubscriberForRequest(ctx context.Context, key *APIKey, email string) (string, error) {
	if key.CredentialSubjectID != "" {
		return key.CredentialSubjectID, nil
	}
	if s.requestIdentities == nil || email == "" || key.InstallationID == "" {
		return "", nil
	}
	subscriberID, err := s.requestIdentities.GetSubscriberForEmail(ctx, key.InstallationID, email)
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
