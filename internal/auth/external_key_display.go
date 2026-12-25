package auth

import (
	"context"
	"errors"
)

func (s *Service) ListExternalAPIKeys(ctx context.Context, installationID string) ([]*ExternalAPIKey, error) {
	keys, err := s.externalKeys.GetForInstallation(ctx, installationID)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		applyCurrentDisplayParts(key)
	}
	return keys, nil
}

func applyCurrentDisplayParts(key *ExternalAPIKey) {
	if len(key.Plaintext) > 0 && (key.KeyPrefix != "" || key.KeySuffix != "") {
		key.KeyPrefix, key.KeySuffix = APITokenDisplayParts(string(key.Plaintext))
	}
}

func (s *Service) SetExternalAPIKeyModelAliases(ctx context.Context, installationID, id string, aliases map[string]string, allowed map[string]struct{}) (*ExternalAPIKey, error) {
	normalized, err := NormalizeModelAliases(aliases, allowed)
	if err != nil {
		return nil, err
	}
	key, err := s.externalKeys.UpdateModelAliases(ctx, installationID, id, normalized)
	s.invalidateAfterExternalKeyUpdate(installationID, err)
	if err != nil {
		return nil, err
	}
	applyCurrentDisplayParts(key)
	return key, nil
}

func (s *Service) SetExternalAPIKeyFundingPriority(ctx context.Context, installationID, id string, priority FundingPriority) (*ExternalAPIKey, error) {
	if priority == "" {
		return nil, ErrInvalidFundingPriority
	}
	normalized, err := NormalizeFundingPriority(priority)
	if err != nil {
		return nil, err
	}
	key, err := s.externalKeys.UpdateFundingPriority(ctx, installationID, id, normalized)
	s.invalidateAfterExternalKeyUpdate(installationID, err)
	if err != nil {
		return nil, err
	}
	applyCurrentDisplayParts(key)
	return key, nil
}

func (s *Service) invalidateAfterExternalKeyUpdate(installationID string, err error) {
	if !errors.Is(err, ErrExternalAPIKeyNotFound) {
		s.invalidateInstallation(installationID)
	}
}
