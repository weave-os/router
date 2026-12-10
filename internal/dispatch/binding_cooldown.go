package dispatch

import (
	"strings"
	"sync"
	"time"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/catalog"
)

const bindingNotFoundCooldown = 5 * time.Minute

type bindingCooldownEntry struct {
	until       time.Time
	consecutive int
}

type bindingKey struct {
	model    string
	provider string
}

type bindingCooldowns struct {
	mu      sync.Mutex
	entries map[bindingKey]bindingCooldownEntry
}

func bindingCooldownKey(model, provider string) (bindingKey, bool) {
	entry, known := catalog.ByID(model)
	if !known || !catalog.IsSharedBinding(provider) {
		return bindingKey{}, false
	}
	for _, binding := range entry.Providers {
		if binding.Provider == provider {
			return bindingKey{model: entry.ID, provider: provider}, true
		}
	}
	return bindingKey{}, false
}

func (c *bindingCooldowns) observe(model, provider string, err error, now time.Time) {
	key, ok := bindingCooldownKey(model, provider)
	if !ok {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.entries[key]
	if !providers.IsUpstreamModelNotFound(err) {
		entry.consecutive = 0
		if entry.until.IsZero() || !now.Before(entry.until) {
			delete(c.entries, key)
			return
		}
		c.entries[key] = entry
		return
	}
	if !entry.until.IsZero() && !now.Before(entry.until) {
		entry = bindingCooldownEntry{}
	}
	entry.consecutive = min(entry.consecutive+1, 2)
	if shouldStrikeBinding(err, entry.consecutive) {
		entry.until = now.Add(bindingNotFoundCooldown)
	}
	if c.entries == nil {
		c.entries = make(map[bindingKey]bindingCooldownEntry)
	}
	c.entries[key] = entry
}

func (c *bindingCooldowns) clear(model, provider string) {
	key, ok := bindingCooldownKey(model, provider)
	if !ok {
		return
	}
	c.mu.Lock()
	delete(c.entries, key)
	c.mu.Unlock()
}

func (c *bindingCooldowns) cooled(model string, now time.Time) map[string]bool {
	canonical, known := catalog.ByID(model)
	if !known {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var out map[string]bool
	for key, entry := range c.entries {
		if entry.until.IsZero() {
			continue
		}
		if !now.Before(entry.until) {
			delete(c.entries, key)
			continue
		}
		if key.model != canonical.ID {
			continue
		}
		if out == nil {
			out = make(map[string]bool)
		}
		out[key.provider] = true
	}
	return out
}

func shouldStrikeBinding(err error, consecutive int) bool {
	if !providers.IsUpstreamModelNotFound(err) {
		return false
	}
	return consecutive >= 2 || providers.UpstreamErrorHasCode(err, "model_not_found") || namesUnknownModel(providers.UpstreamErrorBodyMessage(err))
}

func namesUnknownModel(message string) bool {
	lower := strings.ToLower(message)
	if strings.Contains(lower, "model_not_found") {
		return true
	}
	return strings.Contains(lower, "model") &&
		(strings.Contains(lower, "not found") || strings.Contains(lower, "does not exist"))
}

func (e *Engine) ObserveBindingFailure(model, provider string, err error, now time.Time) {
	e.bindingCooldowns.observe(model, provider, err, now)
}

func (e *Engine) ClearBinding(model, provider string) {
	e.bindingCooldowns.clear(model, provider)
}

func (e *Engine) CooledProviders(model string, now time.Time) map[string]bool {
	return e.bindingCooldowns.cooled(model, now)
}
