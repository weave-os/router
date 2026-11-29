package auth

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"

	"weave-os/router/internal/observability"
)

const verificationTimeout = 5 * time.Second
const platformFreshness = 30 * time.Second

var errVerificationChanged = errors.New("auth: installation changed during API key verification; retry")

type verificationCache struct {
	APIKeyCache
	mu      sync.RWMutex
	flights singleflight.Group
	changes *verificationChange
}

type verificationChange struct {
	installationID string
	next           *verificationChange
}

func (start *verificationChange) invalidates(entry CachedKey) bool {
	if entry.APIKey == nil {
		return false
	}
	for change := start; change.next != nil; change = change.next {
		if change.installationID == entry.APIKey.InstallationID {
			return true
		}
	}
	return false
}

type verifiedEntry struct {
	entry CachedKey
	start *verificationChange
}

func (s *Service) APIKeyInvalidator() InstallationInvalidator { return s.cache }

func (c *verificationCache) InvalidateInstallation(id string) {
	if id == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.APIKeyCache.InvalidateInstallation(id)
	c.changes.installationID = id
	c.changes.next = new(verificationChange)
	c.changes = c.changes.next
}

func (c *verificationCache) cachedVerification(key, hash string, now Clock) (CachedKey, bool) {
	entry, ok := c.Get(key)
	if key != hash {
		at := now.Now()
		if !ok || (!entry.Negative && !at.Before(entry.platformValidUntil)) {
			entry, ok = c.Get(hash)
		}
		if !entry.Negative && !at.Before(entry.platformValidUntil) {
			return CachedKey{}, false
		}
		entry.ExternalKeys = nil
	}
	return entry, ok && (entry.Negative || entry.APIKey != nil)
}

func (s *Service) verificationEntry(ctx context.Context, hash string, full bool) (CachedKey, error) {
	key := hash
	if !full {
		key = "platform:" + hash
	}
	c := s.cache
	if entry, ok := c.cachedVerification(key, hash, s.now); ok {
		return entry, nil
	}
	wait, cancel := context.WithTimeout(ctx, verificationTimeout)
	defer cancel()
	for range 2 {
		if err := wait.Err(); err != nil {
			return CachedKey{}, err
		}
		ch := c.flights.DoChan(key, func() (any, error) {
			return s.fillVerification(ctx, key, hash, full)
		})
		select {
		case <-wait.Done():
			return CachedKey{}, wait.Err()
		case result := <-ch:
			if result.Err != nil {
				return CachedKey{}, result.Err
			}
			verified, ok := result.Val.(verifiedEntry)
			if !ok {
				return CachedKey{}, ErrInvalidToken
			}
			c.mu.RLock()
			stale := verified.start.invalidates(verified.entry)
			c.mu.RUnlock()
			if stale {
				continue
			}
			return verified.entry, nil
		}
	}
	return CachedKey{}, errVerificationChanged
}

func (s *Service) fillVerification(ctx context.Context, key, hash string, full bool) (verifiedEntry, error) {
	c := s.cache
	c.mu.RLock()
	start := c.changes
	c.mu.RUnlock()
	if entry, ok := c.cachedVerification(key, hash, s.now); ok {
		return verifiedEntry{entry, start}, nil
	}
	fetch, cancel := context.WithTimeout(context.WithoutCancel(ctx), verificationTimeout)
	defer cancel()
	validUntil := s.now.Now().Add(platformFreshness)
	entry, cacheable, err := s.loadVerification(fetch, hash, full)
	if entry.APIKey != nil {
		entry.platformValidUntil = validUntil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if cacheable && !start.invalidates(entry) {
		c.Set(key, entry)
	}
	return verifiedEntry{entry, start}, err
}

func (s *Service) loadVerification(ctx context.Context, hash string, full bool) (CachedKey, bool, error) {
	apiKey, installation, err := s.apiKeys.GetActiveByHashWithInstallation(ctx, hash)
	if errors.Is(err, sql.ErrNoRows) {
		return CachedKey{Negative: true}, true, nil
	}
	if err != nil {
		return CachedKey{}, false, err
	}
	if apiKey.Scope.Normalized() != ScopeRouting {
		return CachedKey{}, false, ErrWrongKeyScope
	}
	entry := CachedKey{APIKey: apiKey, Installation: installation}
	var reads errgroup.Group
	if full && s.externalKeys != nil {
		reads.Go(func() error {
			keys, err := s.externalKeys.GetForInstallation(ctx, apiKey.InstallationID)
			entry.ExternalKeys = keys
			if err != nil {
				observability.FromContext(ctx).Warn("Failed to fetch external API keys", "installation_id", apiKey.InstallationID, "err", err)
			}
			return err
		})
	}
	if s.clusterModelLists != nil {
		reads.Go(func() error {
			lists, err := s.clusterModelLists.GetForAPIKey(ctx, apiKey.ID)
			if err != nil {
				observability.FromContext(ctx).Warn("Failed to fetch cluster model lists", "api_key_id", apiKey.ID, "err", err)
			} else {
				entry.ClusterModelLists = lists
			}
			return err
		})
	}
	err = reads.Wait()
	return entry, err == nil, nil
}
