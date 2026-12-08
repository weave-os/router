package dispatch

import (
	"time"

	"weave-os/router/internal/router/catalog"
)

type BindingHealth struct {
	ttl time.Duration
	now func() time.Time
}

func NewBindingHealth(ttl time.Duration, now func() time.Time) *BindingHealth {
	if now == nil {
		now = time.Now
	}
	return &BindingHealth{ttl: ttl, now: now}
}

func (h *BindingHealth) Strike(provider, upstreamID string) {}

func (h *BindingHealth) Struck(provider, upstreamID string) bool { return false }

func (h *BindingHealth) Usable(catalogID string, bindings []catalog.ProviderBinding) []catalog.ProviderBinding {
	return bindings
}

func WithBindingHealth(health *BindingHealth) Option {
	return func(e *Executor) { e.bindingHealth = health }
}
