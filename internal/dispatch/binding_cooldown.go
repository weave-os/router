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

type bindingCooldowns struct {
	mu      sync.Mutex
	entries map[string]bindingCooldownEntry
}

func bindingCooldownKey(model, provider string) (string, bool) {
	if model == "" || !catalog.IsSharedBinding(provider) {
		return "", false
	}
	if _, ok := catalog.BindingFor(model, provider); !ok {
		return "", false
	}
	return model + "|" + provider, true
}

func (c *bindingCooldowns) observe(model, provider string, err error, now time.Time) {
	key, ok := bindingCooldownKey(model, provider)
	if !ok {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]bindingCooldownEntry)
	}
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
		entry.until = time.Time{}
	}
	entry.consecutive++
	if shouldStrikeBinding(err, entry.consecutive) {
		entry.until = now.Add(bindingNotFoundCooldown)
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
	c.mu.Lock()
	defer c.mu.Unlock()
	var out map[string]bool
	prefix := model + "|"
	for key, entry := range c.entries {
		if entry.until.IsZero() || !strings.HasPrefix(key, prefix) {
			continue
		}
		if !now.Before(entry.until) {
			delete(c.entries, key)
			continue
		}
		if out == nil {
			out = make(map[string]bool)
		}
		out[key[len(prefix):]] = true
	}
	return out
}

func shouldStrikeBinding(err error, consecutive int) bool {
	if !providers.IsUpstreamModelNotFound(err) {
		return false
	}
	return namesUnknownModel(providers.UpstreamErrorBodyMessage(err)) || consecutive >= 2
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
