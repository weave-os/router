package auth

import (
	"context"
	"sync"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"

	"weave-os/router/internal/observability"
)

const (
	apiKeyLastUsedCoalesceInterval = time.Minute
	usageMarkConfirmationCapacity  = 50_000
)

type lastUsedRefreshes struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func (r *lastUsedRefreshes) claim(id string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if last, ok := r.last[id]; ok && now.Sub(last) < apiKeyLastUsedCoalesceInterval {
		return false
	}
	for key, last := range r.last {
		if now.Sub(last) >= apiKeyLastUsedCoalesceInterval {
			delete(r.last, key)
		}
	}
	if r.last == nil {
		r.last = make(map[string]time.Time)
	}
	r.last[id] = now
	return true
}

func (r *lastUsedRefreshes) release(id string, claimedAt time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.last[id].Equal(claimedAt) {
		delete(r.last, id)
	}
}

type usageMarks struct {
	firstUseConfirmed           *lru.Cache[string, struct{}]
	firstRequestServedConfirmed *lru.Cache[string, struct{}]
	lastUsed                    lastUsedRefreshes
}

func newUsageMarks() usageMarks {
	firstUse, _ := lru.New[string, struct{}](usageMarkConfirmationCapacity)
	firstRequestServed, _ := lru.New[string, struct{}](usageMarkConfirmationCapacity)
	return usageMarks{
		firstUseConfirmed:           firstUse,
		firstRequestServedConfirmed: firstRequestServed,
	}
}

func (m *usageMarks) confirmFirstUse(id string) {
	if m.firstUseConfirmed == nil || id == "" {
		return
	}
	m.firstUseConfirmed.Add(id, struct{}{})
}

func (m *usageMarks) firstUseKnown(id string) bool {
	return m.firstUseConfirmed != nil && id != "" && m.firstUseConfirmed.Contains(id)
}

func (m *usageMarks) confirmFirstRequestServed(id string) {
	if m.firstRequestServedConfirmed == nil || id == "" {
		return
	}
	m.firstRequestServedConfirmed.Add(id, struct{}{})
}

func (m *usageMarks) firstRequestServedKnown(id string) bool {
	return m.firstRequestServedConfirmed != nil && id != "" && m.firstRequestServedConfirmed.Contains(id)
}

func (s *Service) fireMarkUsed(ctx context.Context, apiKey *APIKey, installation *Installation) {
	if apiKey == nil {
		return
	}
	now := s.now()
	firstUseSettled := apiKey.LastUsedAt != nil || s.usageMarks.firstUseKnown(apiKey.ID)
	if !s.usageMarks.lastUsed.claim(apiKey.ID, now) {
		return
	}
	log := observability.Get().With("api_key_id", apiKey.ID)
	observability.SafeGoContext(ctx, log, 2*time.Second, "fireMarkUsed", func(ctx context.Context) {
		settled := false
		defer func() {
			if !settled {
				s.usageMarks.lastUsed.release(apiKey.ID, now)
			}
		}()
		if firstUseSettled {
			if err := s.apiKeys.RefreshLastUsed(ctx, apiKey.ID); err != nil {
				log.Warn("Failed to refresh router api key last used", "err", err)
				return
			}
			settled = true
			return
		}
		firstUse, err := s.apiKeys.MarkUsed(ctx, apiKey.ID)
		if err != nil {
			log.Warn("Failed to mark router api key used", "err", err)
			return
		}
		settled = true
		s.usageMarks.confirmFirstUse(apiKey.ID)
		if firstUse && s.onboarding != nil && installation != nil && apiKey.Scope.Normalized() == ScopeRouting {
			s.onboarding.APIKeyFirstUsed(APIKeyFirstUsedEvent{
				InstallationExternalID: installation.ExternalID,
				CredentialSubjectID:    apiKey.CredentialSubjectID,
				APIKeyID:               apiKey.ID,
				Harness:                apiKey.Harness,
				OccurredAt:             now,
			})
		}
	})
}

func (s *Service) fireMarkFirstRequestServed(ctx context.Context, installation *Installation) {
	if installation == nil || installation.ID == "" {
		return
	}
	if installation.FirstRequestServedAt != nil || s.usageMarks.firstRequestServedKnown(installation.ID) {
		return
	}
	log := observability.Get().With("installation_id", installation.ID)
	observability.SafeGoContext(ctx, log, 2*time.Second, "fireMarkFirstRequestServed", func(ctx context.Context) {
		if err := s.installations.MarkFirstRequestServed(ctx, installation.ID); err != nil {
			log.Warn("Failed to mark installation first request served", "err", err)
			return
		}
		s.usageMarks.confirmFirstRequestServed(installation.ID)
	})
}
