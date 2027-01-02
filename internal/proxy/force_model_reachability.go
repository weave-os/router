package proxy

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"weave-os/router/internal/conversation"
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
		if errors.Is(err, credentials.ErrWeaveCreditsDisabled) {
			return "", &ForcedModelExcludedError{
				Model:           model,
				Reason:          credentials.ForcedModelUnfundedReason,
				CreditsDisabled: true,
				FundingError:    err,
			}
		}
		return "", &ForcedModelExcludedError{Model: model, Reason: err.Error()}
	}
	if reachable, ok := r.reachableBinding(ctx, model, binding, enabled); ok {
		return reachable, nil
	}
	return "", forcedModelRefused(conversation.RefusedUnreachable, model, fmt.Sprintf("%s is served by %s, which this key can't reach here (available: %s)",
		model, binding, strings.Join(routingpolicy.SortedEnabledKeys(enabled), ", ")))
}

func (r forceModelResolver) reachableBinding(ctx context.Context, model, binding string, enabled map[string]struct{}) (string, bool) {
	if enabled == nil {
		return binding, true
	}
	gateways := r.s.gatewayProvidersForRequest(ctx)
	candidates := append([]string{binding}, r.s.servableBindings(ctx, model, binding)...)
	if len(gateways) > 0 {
		candidates = r.s.customBindingsForRequest(ctx)[model]
	}
	for _, candidate := range candidates {
		if _, ok := enabled[candidate]; !ok {
			continue
		}
		permitted, refusal := r.s.forcedModelBinding(ctx, model, candidate)
		if _, gateway := gateways[candidate]; refusal == nil && (gateway || permitted == candidate) {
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
