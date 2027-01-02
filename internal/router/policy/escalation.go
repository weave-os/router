package policy

import (
	"context"
	"errors"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/eligibility"
	"weave-os/router/internal/router/escalation"
)

func preferMaxEscalation(ctx context.Context, req router.Request, resolved ResolvedCandidates, pick *SelectionPick, selectionErr error) string {
	if selectionErr != nil && !errors.Is(selectionErr, ErrNoEligibleArm) {
		return ""
	}
	if req.Escalation == nil || !req.Escalation.Escalate ||
		req.ShadowMode || req.ForceCluster != "" || req.ForceModel != "" {
		return ""
	}
	identity, managed := requestcontext.ServingIdentityFromContext(ctx)
	if !managed || identity.Plan != "max" || req.ProductEligibility.Product() != eligibility.ProductMaxSubscription ||
		!flags.BoolOr(ctx, flags.KeyMaxEscalationKimi, false) {
		return ""
	}
	_, explicitTarget := req.ClusterArmOverrides[escalation.TargetClusterLabel]
	_, explicitMaximum := req.ClusterArmOverrides[string(escalation.Maximum)]
	if _, pinned := router.HonouredPolicyPin(ctx); pinned || explicitTarget || explicitMaximum {
		return ""
	}
	for _, candidate := range resolved.Candidates {
		model, ok := catalog.ByID(candidate.CatalogID)
		if !ok || !model.MaxEscalationTarget {
			continue
		}
		if _, blocked := req.Candidates.HardFilterViolation(candidate.CatalogID); blocked || req.Candidates.AutomaticallyExcludes(candidate.CatalogID) {
			continue
		}
		pick.Group = string(escalation.Maximum)
		pick.Arm = candidate.RosterID
		pick.Trace.SelectedArm = pick.Arm
		pick.Trace.SelectedGroup = pick.Group
		pick.Trace.OverrideReason = router.SelectionOverrideEscalation
		return candidate.CatalogID
	}
	return ""
}

func (r *SidecarRouter) selectWithEscalation(ctx context.Context, req router.Request, original SelectionInput, resolved ResolvedCandidates) (SelectionPick, *escalation.Decision, error) {
	input, decision, constrained := constrainEscalation(req, original, resolved)
	pick, err := r.selectEscalationArm(ctx, req, input, resolved, constrained)
	if decision != nil && decision.Effective == escalation.Maximum {
		decision.TurnOnlyTarget = preferMaxEscalation(ctx, req, resolved, &pick, err)
		if decision.TurnOnlyTarget != "" {
			decision.Constrained = true
			return pick, decision, nil
		}
	}
	for err != nil && constrained && errors.Is(err, ErrNoEligibleArm) {
		input, decision, constrained = fallbackEscalation(req, original, resolved, decision)
		pick, err = r.selectEscalationArm(ctx, req, input, resolved, constrained)
	}
	if err == nil && decision != nil {
		decision.Constrained = constrained
	}
	return pick, decision, err
}

func (r *SidecarRouter) selectEscalationArm(ctx context.Context, req router.Request, input SelectionInput, resolved ResolvedCandidates, constrained bool) (SelectionPick, error) {
	pick, err := r.armSelector(ctx, input)
	if !constrained || (err != nil && !errors.Is(err, ErrNoEligibleArm)) {
		return pick, err
	}
	group := pick.Group
	if group == "" {
		group = input.ForcedGroup
	}
	overrides := escalationArmOverrides(req.ClusterArmOverrides, group)
	if _, hasOverride := overrides[group]; !hasOverride {
		return pick, err
	}
	override, overrideErr := ApplyClusterArmOverridesRequireMatch(overrides, pick.RankedFallback, resolved, pick.Arm, group)
	if overrideErr != nil {
		return SelectionPick{}, ErrNoEligibleArm
	}
	pick.Group = override.Group
	pick.Arm = override.RosterID
	return pick, nil
}

func escalationArmOverrides(overrides map[string][]string, groups ...string) map[string][]string {
	target, hasTarget := overrides[escalation.TargetClusterLabel]
	if !hasTarget {
		return overrides
	}
	escalated := make(map[string][]string, len(groups))
	for _, group := range groups {
		escalated[group] = target
	}
	return escalated
}

func constrainEscalation(req router.Request, input SelectionInput, resolved ResolvedCandidates) (SelectionInput, *escalation.Decision, bool) {
	if req.Escalation == nil || req.ForceCluster != "" || req.ForceModel != "" {
		return input, nil, false
	}
	base := escalation.Group(input.PredictedLabel)
	if escalation.Rank(base) < 0 {
		return input, nil, false
	}
	effective := escalation.Higher(base, req.Escalation.Floor)
	decision := &escalation.Decision{Baseline: base, Effective: effective, Outcome: escalation.OutcomeBelowThreshold}
	hasFloor := escalation.Rank(req.Escalation.Floor) >= 0
	if hasFloor {
		decision.Outcome = escalation.OutcomeFloor
	}
	if req.Escalation.Escalate {
		if effective == escalation.Maximum {
			decision.Outcome = escalation.OutcomeMaximum
		} else {
			effective = escalation.Maximum
			decision.Effective = effective
			decision.Outcome = escalation.OutcomePromoted
		}
	}
	if !hasFloor && decision.Outcome != escalation.OutcomePromoted {
		return input, decision, false
	}
	if constrained, available := escalationGroupInput(req, input, resolved, effective); available {
		return constrained, decision, true
	}
	return fallbackEscalation(req, input, resolved, decision)
}

func fallbackEscalation(req router.Request, input SelectionInput, resolved ResolvedCandidates, decision *escalation.Decision) (SelectionInput, *escalation.Decision, bool) {
	failedGroup := decision.Effective
	decision.Constrained = false
	decision.Outcome = escalation.OutcomeNoTarget
	if escalation.Rank(req.Escalation.Floor) >= 0 {
		floorGroup := escalation.Higher(decision.Baseline, req.Escalation.Floor)
		if floorGroup != failedGroup {
			if constrained, available := escalationGroupInput(req, input, resolved, floorGroup); available {
				decision.Effective = floorGroup
				return constrained, decision, true
			}
		}
	}
	decision.Effective = decision.Baseline
	return input, decision, false
}

func escalationGroupInput(_ router.Request, input SelectionInput, _ ResolvedCandidates, effective escalation.Group) (SelectionInput, bool) {
	group := string(effective)
	if _, classified := input.ClassProbabilities[group]; classified {
		input.ForcedGroup = group
		return input, true
	}
	return input, false
}
