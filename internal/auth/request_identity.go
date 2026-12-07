package auth

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/hashicorp/golang-lru/v2/expirable"
)

type RequestIdentityRepository interface {
	GetSubscriberForEmail(ctx context.Context, installationID, email string) (string, error)
}

const (
	requestIdentityCacheSize = 8192
	requestIdentityCacheTTL  = 30 * time.Second
)

func (s *Service) WithRequestIdentities(repo RequestIdentityRepository) *Service {
	s.requestIdentities = repo
	s.requestIdentityCache = expirable.NewLRU[string, string](requestIdentityCacheSize, nil, requestIdentityCacheTTL)
	return s
}
func (s *Service) AllowanceSubscriberForRequest(ctx context.Context, key *APIKey, email string) (string, error) {
	if key == nil {
		return "", nil
	}
	if key.CredentialSubjectID != "" {
		return key.CredentialSubjectID, nil
	}
	if s.requestIdentities == nil || email == "" || key.InstallationID == "" {
		return "", nil
	}
	cacheKey := key.InstallationID + "|" + email
	if subscriberID, hit := s.requestIdentityCache.Get(cacheKey); hit {
		return subscriberID, nil
	}
	subscriberID, err := s.requestIdentities.GetSubscriberForEmail(ctx, key.InstallationID, email)
	if errors.Is(err, sql.ErrNoRows) {
		subscriberID, err = "", nil
	}
	if err != nil {
		return "", err
	}
	s.requestIdentityCache.Add(cacheKey, subscriberID)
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
