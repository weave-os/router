package dispatch

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"weave-os/router/internal/inference"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/catalog"
)

type bindingKey struct {
	provider   string
	upstreamID string
}

type BindingHealth struct {
	ttl    time.Duration
	now    func() time.Time
	struck sync.Map
}

func NewBindingHealth(ttl time.Duration, now func() time.Time) *BindingHealth {
	if now == nil {
		now = time.Now
	}
	return &BindingHealth{ttl: ttl, now: now}
}

func (h *BindingHealth) enabled() bool {
	return h != nil && h.ttl > 0 && h.now != nil
}

func (h *BindingHealth) Strike(provider, upstreamID string) {
	if !h.enabled() || provider == "" || upstreamID == "" {
		return
	}
	h.struck.Store(bindingKey{provider: provider, upstreamID: upstreamID}, h.now().Add(h.ttl))
}

func (h *BindingHealth) Struck(provider, upstreamID string) bool {
	if !h.enabled() {
		return false
	}
	key := bindingKey{provider: provider, upstreamID: upstreamID}
	value, ok := h.struck.Load(key)
	if !ok {
		return false
	}
	expiry, _ := value.(time.Time)
	if h.now().Before(expiry) {
		return true
	}
	h.struck.CompareAndDelete(key, value)
	return false
}

func (h *BindingHealth) Usable(catalogID string, bindings []catalog.ProviderBinding) []catalog.ProviderBinding {
	return h.usable(nil, catalogID, bindings)
}

func (h *BindingHealth) usable(log *slog.Logger, catalogID string, bindings []catalog.ProviderBinding) []catalog.ProviderBinding {
	if !h.enabled() || len(bindings) < 2 {
		return bindings
	}
	kept := make([]catalog.ProviderBinding, 0, len(bindings))
	var skipped []catalog.ProviderBinding
	for _, binding := range bindings {
		if h.Struck(binding.Provider, boundUpstreamID(catalogID, binding)) {
			skipped = append(skipped, binding)
			continue
		}
		kept = append(kept, binding)
	}
	if len(skipped) == 0 || len(kept) == 0 {
		return bindings
	}
	if log == nil {
		return kept
	}
	for _, binding := range skipped {
		log.Info("Skipping binding in model_not_found cooldown", "provider", binding.Provider, "model", catalogID)
	}
	return kept
}

func (h *BindingHealth) recordAttemptFailure(ctx context.Context, target inference.Target, err error) {
	if !h.enabled() || upstreamStatus(err) != http.StatusNotFound || !providers.IsUpstreamModelNotFound(err) {
		return
	}
	if !deploymentKeyedAttempt(ctx) {
		return
	}
	upstreamID := catalog.UpstreamIDFor(target.CatalogID, target.UpstreamID)
	h.Strike(target.Provider, upstreamID)
	observability.FromContext(ctx).Info("Binding struck after model_not_found", "provider", target.Provider, "model", target.CatalogID, "cooldown_seconds", int(h.ttl/time.Second))
}

func (e *Executor) failedAttemptReason(ctx context.Context, target inference.Target, err error) string {
	reason := failureReason(err)
	if reason == FailureReasonUpstreamModelNotFound {
		e.bindingHealth.recordAttemptFailure(ctx, target, err)
	}
	return reason
}

func deploymentKeyedAttempt(ctx context.Context) bool {
	creds := requestcontext.CredentialsFromContext(ctx)
	if creds == nil {
		return true
	}
	return creds.Source == "" && len(creds.APIKey) == 0 && creds.BaseURL == "" && !creds.OAuth
}

func boundUpstreamID(catalogID string, binding catalog.ProviderBinding) string {
	if binding.UpstreamID == "" {
		if declared, ok := catalog.BindingFor(catalogID, binding.Provider); ok {
			return catalog.UpstreamIDFor(catalogID, declared.UpstreamID)
		}
	}
	return catalog.UpstreamIDFor(catalogID, binding.UpstreamID)
}

func WithBindingHealth(health *BindingHealth) Option {
	return func(e *Executor) { e.bindingHealth = health }
}
