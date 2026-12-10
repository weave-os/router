package auth

import (
	"context"
	"sync"
	"time"

	"weave-os/router/internal/observability"

	lru "github.com/hashicorp/golang-lru/v2"
)

const (
	apiKeyMarkInterval     = time.Minute
	usageTrackerMaxEntries = 16_384
)

type apiKeyLastUsedRefresher interface {
	RefreshLastUsed(ctx context.Context, id string) error
}

type apiKeyUsageState struct {
	confirmedFirstUse bool
	lastMarkedAt      time.Time
	inFlight          bool
	token             uint64
}

type firstRequestState struct {
	confirmed bool
	inFlight  bool
	token     uint64
}

type apiKeyUsageTracker struct {
	mu            sync.Mutex
	maxEntries    int
	nextToken     uint64
	apiKeys       *lru.Cache[string, apiKeyUsageState]
	installations *lru.Cache[string, firstRequestState]
}

func (t *apiKeyUsageTracker) ensureInitializedLocked() {
	limit := t.maxEntries
	if limit <= 0 {
		limit = usageTrackerMaxEntries
	}
	if t.apiKeys == nil {
		t.apiKeys, _ = lru.New[string, apiKeyUsageState](limit)
	}
	if t.installations == nil {
		t.installations, _ = lru.New[string, firstRequestState](limit)
	}
}

func (t *apiKeyUsageTracker) claimAPIKey(apiKey *APIKey, now time.Time) (bool, bool, uint64) {
	if apiKey == nil || apiKey.ID == "" {
		return false, false, 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ensureInitializedLocked()

	state, _ := t.apiKeys.Get(apiKey.ID)
	if state.inFlight {
		return false, false, 0
	}
	confirmedFirstUse := state.confirmedFirstUse || apiKey.LastUsedAt != nil
	if confirmedFirstUse {
		if !state.lastMarkedAt.IsZero() && now.Sub(state.lastMarkedAt) < apiKeyMarkInterval {
			return false, false, 0
		}
		if state.lastMarkedAt.IsZero() && apiKey.LastUsedAt != nil {
			elapsed := now.Sub(*apiKey.LastUsedAt)
			if elapsed >= 0 && elapsed < apiKeyMarkInterval {
				state.confirmedFirstUse = true
				state.lastMarkedAt = *apiKey.LastUsedAt
				t.apiKeys.Add(apiKey.ID, state)
				return false, false, 0
			}
		}
	}
	t.nextToken++
	token := t.nextToken
	state.confirmedFirstUse = confirmedFirstUse
	state.inFlight = true
	state.token = token
	t.apiKeys.Add(apiKey.ID, state)
	return true, confirmedFirstUse, token
}

func (t *apiKeyUsageTracker) completeAPIKey(id string, token uint64, now time.Time, succeeded bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ensureInitializedLocked()

	state, ok := t.apiKeys.Get(id)
	if !ok {
		if succeeded {
			t.apiKeys.Add(id, apiKeyUsageState{
				confirmedFirstUse: true,
				lastMarkedAt:      now,
			})
		}
		return
	}
	if state.inFlight && state.token != token {
		return
	}
	state.inFlight = false
	if succeeded {
		state.confirmedFirstUse = true
		state.lastMarkedAt = now
	}
	t.apiKeys.Add(id, state)
}

func (t *apiKeyUsageTracker) claimFirstRequest(installationID string, installation *Installation) (string, uint64, bool) {
	if installation != nil && installation.FirstRequestServedAt != nil {
		return "", 0, false
	}
	if installationID == "" && installation != nil {
		installationID = installation.ID
	}
	if installationID == "" {
		return "", 0, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ensureInitializedLocked()

	state, _ := t.installations.Get(installationID)
	if state.confirmed || state.inFlight {
		return "", 0, false
	}
	t.nextToken++
	token := t.nextToken
	t.installations.Add(installationID, firstRequestState{inFlight: true, token: token})
	return installationID, token, true
}

func (t *apiKeyUsageTracker) completeFirstRequest(installationID string, token uint64, succeeded bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ensureInitializedLocked()

	if succeeded {
		t.installations.Add(installationID, firstRequestState{confirmed: true})
		return
	}
	if state, ok := t.installations.Get(installationID); ok && state.token == token {
		t.installations.Remove(installationID)
	}
}

func (s *Service) fireMarkUsed(ctx context.Context, apiKey *APIKey, installation *Installation) {
	if apiKey == nil || s.apiKeys == nil {
		return
	}
	now := s.now()
	shouldRun, refreshOnly, token := s.usageTracker.claimAPIKey(apiKey, now)
	if !shouldRun {
		return
	}
	log := observability.Get().With("api_key_id", apiKey.ID)
	observability.SafeGoContext(ctx, log, 2*time.Second, "fireMarkUsed", func(ctx context.Context) {
		succeeded := false
		defer func() {
			s.usageTracker.completeAPIKey(apiKey.ID, token, now, succeeded)
		}()
		if refreshOnly {
			if refresher, ok := s.apiKeys.(apiKeyLastUsedRefresher); ok {
				if err := refresher.RefreshLastUsed(ctx, apiKey.ID); err != nil {
					log.Warn("Failed to refresh router api key last_used_at", "err", err)
					return
				}
				succeeded = true
				return
			}
		}
		firstUse, err := s.apiKeys.MarkUsed(ctx, apiKey.ID)
		if err != nil {
			log.Warn("Failed to mark router api key used", "err", err)
			return
		}
		succeeded = true
		if !refreshOnly && firstUse && s.onboarding != nil && installation != nil && apiKey.Scope.Normalized() == ScopeRouting {
			s.onboarding.APIKeyFirstUsed(APIKeyFirstUsedEvent{
				InstallationExternalID: installation.ExternalID,
				CredentialSubjectID:    apiKey.CredentialSubjectID,
				APIKeyID:               apiKey.ID,
				Harness:                apiKey.Harness,
				OccurredAt:             s.now(),
			})
		}
	})
}

func (s *Service) fireMarkFirstRequestServed(ctx context.Context, installationID string, installation *Installation) {
	if s.installations == nil {
		return
	}
	targetID, token, shouldRun := s.usageTracker.claimFirstRequest(installationID, installation)
	if !shouldRun {
		return
	}
	log := observability.Get().With("installation_id", targetID)
	observability.SafeGoContext(ctx, log, 2*time.Second, "fireMarkFirstRequestServed", func(ctx context.Context) {
		succeeded := false
		defer func() {
			s.usageTracker.completeFirstRequest(targetID, token, succeeded)
		}()
		if err := s.installations.MarkFirstRequestServed(ctx, targetID); err != nil {
			log.Warn("Failed to mark installation first request served", "err", err)
			return
		}
		succeeded = true
	})
}
