package proxy

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/routingpolicy"
)

func (r forceModelResolver) reachableForcedBinding(ctx context.Context, model, provider string) (string, *ForcedModelExcludedError) {
	binding, refusal := r.s.forcedModelBinding(ctx, model, provider)
	if refusal != nil || r.surface == "" {
		return binding, refusal
	}
	enabled, err := providersReachableIgnoringSessionStrikeOuts(ctx, r.s, r.surface, r.headers)
	if err != nil {
		return "", &ForcedModelExcludedError{Model: model, Reason: err.Error(), CreditsDisabled: errors.Is(err, credentials.ErrWeaveCreditsDisabled)}
	}
	if reachable, ok := r.reachableBinding(ctx, model, binding, enabled); ok {
		return reachable, nil
	}
	return "", forcedModelExcluded(model, fmt.Sprintf("%s is served by %s, which this key can't reach here (available: %s)",
		model, binding, strings.Join(routingpolicy.SortedEnabledKeys(enabled), ", ")))
}

func (r forceModelResolver) reachableBinding(ctx context.Context, model, binding string, enabled map[string]struct{}) (string, bool) {
	if enabled == nil {
		return binding, true
	}
	gateways := r.s.gatewayProvidersForRequest(ctx)
	candidates := append([]string{binding}, r.s.servableBindings(model, binding)...)
	if len(gateways) > 0 {
		candidates = r.s.customBindingsForRequest(ctx)[model]
	}
	for _, candidate := range candidates {
		if _, ok := enabled[candidate]; ok && r.permitsBinding(ctx, gateways, model, candidate) {
			return candidate, true
		}
	}
	return "", false
}

func (r forceModelResolver) permitsBinding(ctx context.Context, gateways map[string]struct{}, model, candidate string) bool {
	permitted, refusal := r.s.forcedModelBinding(ctx, model, candidate)
	if refusal != nil {
		return false
	}
	if _, gateway := gateways[candidate]; gateway {
		return true
	}
	return permitted == candidate
}

func (r forceModelResolver) servedBinding(ctx context.Context, model, provider string, enabled map[string]struct{}) (string, *ForcedModelExcludedError) {
	binding, refusal := r.s.forcedModelBinding(ctx, model, provider)
	if refusal != nil {
		return "", refusal
	}
	if reachable, ok := r.reachableBinding(ctx, model, binding, enabled); ok {
		return reachable, nil
	}
	return binding, nil
}
