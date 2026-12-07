package proxy

import (
	"context"
	"fmt"
	"strings"

	"weave-os/router/internal/routingpolicy"
)

func (r forceModelResolver) reachableForcedBinding(ctx context.Context, model, provider string) (string, *ForcedModelExcludedError) {
	binding, refusal := r.s.forcedModelBinding(ctx, model, provider)
	if refusal != nil || r.surface == "" {
		return binding, refusal
	}
	enabled, err := providersReachableIgnoringSessionStrikeOuts(ctx, r.s, r.surface, r.headers)
	if err != nil {
		return "", forcedModelExcluded(model, err.Error())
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
	for _, candidate := range append([]string{binding}, r.s.servableBindings(model, binding)...) {
		if _, ok := enabled[candidate]; !ok {
			continue
		}
		if permitted, refusal := r.s.forcedModelBinding(ctx, model, candidate); refusal == nil && permitted == candidate {
			return candidate, true
		}
	}
	return "", false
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
