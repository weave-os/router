package auth

import (
	"context"
	"database/sql"
	"errors"

	"weave-os/router/internal/observability"
)

func (s *Service) VerifyAPIKey(ctx context.Context, rawToken string) (*Installation, *APIKey, []*ExternalAPIKey, []ClusterModelList, error) {
	return s.verifyAPIKey(ctx, rawToken, true)
}

func (s *Service) VerifyPlatformAPIKey(ctx context.Context, rawToken string) (*Installation, *APIKey, []ClusterModelList, error) {
	installation, key, _, lists, err := s.verifyAPIKey(ctx, rawToken, false)
	return installation, key, lists, err
}

func (s *Service) verifyAPIKey(ctx context.Context, rawToken string, includeUpstreamKeys bool) (*Installation, *APIKey, []*ExternalAPIKey, []ClusterModelList, error) {
	if !HasAPIKeyPrefix(rawToken) {
		return nil, nil, nil, nil, ErrInvalidPrefix
	}
	if IsSessionToken(rawToken) {
		return nil, nil, nil, nil, ErrInvalidToken
	}

	keyHash := HashAPIKeySHA256(rawToken)

	if cached, ok := s.cache.Get(keyHash); ok {
		if cached.Negative {
			return nil, nil, nil, nil, rejectToken(RejectionUnknownAPIKey)
		}
		if cached.APIKey != nil {
			if cached.APIKey.Scope.Normalized() != ScopeRouting {
				return nil, nil, nil, nil, ErrWrongKeyScope
			}
			s.fireMarkUsed(ctx, cached.APIKey, cached.Installation)
			s.fireMarkFirstRequestServed(ctx, cached.APIKey.InstallationID)
			if !includeUpstreamKeys {
				return cached.Installation, cached.APIKey, nil, cached.ClusterModelLists, nil
			}
			return cached.Installation, cached.APIKey, s.resolveUpstreamSecrets(ctx, cached.ExternalKeys), cached.ClusterModelLists, nil
		}
	}

	preReadSeq := s.cache.Generation()
	apiKey, installation, err := s.apiKeys.GetActiveByHashWithInstallation(ctx, keyHash)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			s.cache.Set(keyHash, CachedKey{Negative: true})
			return nil, nil, nil, nil, rejectToken(RejectionUnknownAPIKey)
		}
		return nil, nil, nil, nil, err
	}

	if apiKey.Scope.Normalized() != ScopeRouting {
		return nil, nil, nil, nil, ErrWrongKeyScope
	}

	var externalKeys []*ExternalAPIKey
	cacheable := true
	if includeUpstreamKeys && s.externalKeys != nil {
		externalKeys, err = s.externalKeys.GetForInstallation(ctx, apiKey.InstallationID)
		if err != nil {
			observability.FromContext(ctx).Warn("Failed to fetch external API keys", "installation_id", apiKey.InstallationID, "err", err)
			cacheable = false
		}
	}

	var clusterModelLists []ClusterModelList
	if s.clusterModelLists != nil {
		clusterModelLists, err = s.clusterModelLists.GetForAPIKey(ctx, apiKey.ID)
		if err != nil {
			observability.FromContext(ctx).Warn("Failed to fetch cluster model lists", "api_key_id", apiKey.ID, "err", err)
			clusterModelLists = nil
			cacheable = false
		}
	}

	if cacheable && includeUpstreamKeys {
		s.cache.SetIfFresh(keyHash, CachedKey{APIKey: apiKey, Installation: installation, ExternalKeys: externalKeys, ClusterModelLists: clusterModelLists}, preReadSeq)
	}
	s.fireMarkUsed(ctx, apiKey, installation)
	s.fireMarkFirstRequestServed(ctx, apiKey.InstallationID)
	return installation, apiKey, s.resolveUpstreamSecrets(ctx, externalKeys), clusterModelLists, nil
}
