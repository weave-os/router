package routingpolicy

import (
	"context"
	"maps"
	"sync"
	"time"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/router/candidates"
)

const GlobalAutomaticExclusionTTL = time.Minute

type GlobalAutomaticExclusionCache struct {
	store candidates.GlobalAutomaticExclusionStore

	mu          sync.Mutex
	byModel     map[string]string
	refreshedAt time.Time
	loaded      bool
	refreshing  bool
}

func NewGlobalAutomaticExclusionCache(store candidates.GlobalAutomaticExclusionStore) *GlobalAutomaticExclusionCache {
	return &GlobalAutomaticExclusionCache{store: store}
}

func (c *GlobalAutomaticExclusionCache) Snapshot(ctx context.Context, now func() time.Time) map[string]string {
	c.mu.Lock()
	if c.loaded && now().Sub(c.refreshedAt) < GlobalAutomaticExclusionTTL {
		byModel := maps.Clone(c.byModel)
		c.mu.Unlock()
		return byModel
	}
	if c.refreshing {
		byModel := maps.Clone(c.byModel)
		c.mu.Unlock()
		return byModel
	}
	c.refreshing = true
	stale, loaded := c.byModel, c.loaded
	c.mu.Unlock()

	byModel, err := c.store.ListGlobalAutomaticRoutingExclusions(ctx)
	byModel = maps.Clone(byModel)
	c.mu.Lock()
	c.refreshing = false
	if err != nil {
		c.mu.Unlock()
		observability.FromContext(ctx).Error("Failed to refresh global automatic-routing exclusions",
			"err", err,
			"serving_stale_snapshot", loaded,
			"cached_model_count", len(stale),
		)
		return maps.Clone(stale)
	}
	c.byModel = byModel
	c.refreshedAt = now()
	c.loaded = true
	c.mu.Unlock()
	return maps.Clone(byModel)
}
