package proxy

import (
	"context"

	"weave-os/router/internal/conversation"
	"weave-os/router/internal/router/candidates"
)

type listModelsResolver struct {
	force          forceModelResolver
	policyExcluded map[string]candidates.ExcludedBy
}

func newListModelsResolver(ctx context.Context, force forceModelResolver) listModelsResolver {
	return listModelsResolver{
		force:          force,
		policyExcluded: candidates.ExcludedModelsBy(forcePolicyExclusionSources(ctx, force.s)),
	}
}

func (r listModelsResolver) Binding(ctx context.Context, model, provider string) (string, *conversation.ForceRefusal) {
	binding, refusal := r.force.Binding(ctx, model, provider)
	if by, excluded := r.policyExcluded[model]; excluded && refusal != nil && refusal.Cause == "" {
		refusal.Cause = policyRefusalCause(by)
	}
	return binding, refusal
}

func policyRefusalCause(by candidates.ExcludedBy) conversation.ForceRefusalCause {
	switch by {
	case candidates.ExcludedByProduct:
		return conversation.RefusedByPlan
	case candidates.ExcludedByOverride, candidates.ExcludedByInstallation:
		return conversation.RefusedByInstallation
	case candidates.ExcludedByAllowlist:
		return conversation.RefusedByOrgList
	case candidates.ExcludedByGateway:
		return conversation.RefusedByGateway
	}
	return ""
}
