package policy

import (
	"context"
	"errors"

	"weave-os/router/internal/router"
	"weave-os/router/internal/router/escalation"
)

func (r *SidecarRouter) selectEscalationArm(ctx context.Context, req router.Request, input SelectionInput, resolved ResolvedCandidates, constrained bool) (SelectionPick, error) {
	pick, err := r.armSelector(ctx, input)
	if !constrained || (err != nil && !errors.Is(err, ErrNoEligibleArm)) {
		return pick, err
	}
	group := pick.Group
	if group == "" {
		group = input.ForcedGroup
	}
	if group == "" {
		group = string(input.MinimumGroup)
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

func slidingThresholdGroupInput(req router.Request, input SelectionInput) SelectionInput {
	if req.Session.SlidingThresholdPinGroup == "" || req.ForceCluster != "" || input.ForcedGroup != "" {
		return input
	}
	classified := escalation.Group(input.PredictedLabel)
	probability, scored := input.ClassProbabilities[input.PredictedLabel]
	if !scored {
		return input
	}
	target, covered := escalation.SlidingThresholdTarget(req.Session.SlidingThresholdPinGroup, classified, probability)
	if !covered || target == "" || target == classified {
		return input
	}
	if _, classifiable := input.ClassProbabilities[string(target)]; !classifiable {
		return input
	}
	input.LeadGroup = string(target)
	return input
}

func escalationGroupInput(_ router.Request, input SelectionInput, _ ResolvedCandidates, effective escalation.Group) (SelectionInput, bool) {
	group := string(effective)
	if _, classified := input.ClassProbabilities[group]; classified {
		input.ForcedGroup = group
		return input, true
	}
	return input, false
}

func unscorableEscalation(req router.Request) (escalation.Group, *escalation.Decision) {
	if req.Escalation == nil || req.ForceCluster != "" || req.ForceModel != "" {
		return "", nil
	}
	hasFloor := escalation.Rank(req.Escalation.Floor) >= 0
	if !hasFloor && !req.Escalation.Escalate {
		return "", nil
	}
	base := req.Session.PreviousPolicyGroup
	effective := escalation.Higher(base, req.Escalation.Floor)
	decision := &escalation.Decision{Baseline: base, Effective: effective, Outcome: escalation.OutcomeBelowThreshold, Constrained: true}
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
	return effective, decision
}

func fallbackUnscorableEscalation(req router.Request, unconstrainedInput, baseInput SelectionInput, decision *escalation.Decision) (SelectionInput, *escalation.Decision, bool) {
	failedGroup := decision.Effective
	decision.Constrained = false
	decision.Outcome = escalation.OutcomeNoTarget
	floorGroup := escalation.Higher(decision.Baseline, req.Escalation.Floor)
	if escalation.Rank(req.Escalation.Floor) >= 0 && floorGroup != failedGroup {
		floorInput := baseInput
		floorInput.MinimumGroup = floorGroup
		decision.Effective = floorGroup
		return floorInput, decision, true
	}
	decision.Effective = decision.Baseline
	fallbackInput := unconstrainedInput
	if escalation.Rank(floorGroup) >= 0 {
		fallbackInput.MinimumGroup = floorGroup
	}
	return fallbackInput, decision, false
}

func (r *SidecarRouter) selectUnscorableArm(ctx context.Context, req router.Request, baseInput SelectionInput, resolved ResolvedCandidates) (SelectionPick, SelectionInput, *escalation.Decision, error) {
	unconstrainedInput := baseInput
	for _, candidate := range resolved.Candidates {
		if candidate.CatalogID == req.RequestedModel {
			unconstrainedInput.PreferredRosterID = candidate.RosterID
			break
		}
	}
	selectionInput := unconstrainedInput
	minimumGroup, escalationDecision := unscorableEscalation(req)
	constrained := escalationDecision != nil
	if constrained {
		selectionInput = baseInput
		selectionInput.MinimumGroup = minimumGroup
	}
	pick, err := r.selectEscalationArm(ctx, req, selectionInput, resolved, constrained)
	for err != nil && constrained && errors.Is(err, ErrNoEligibleArm) {
		selectionInput, escalationDecision, constrained = fallbackUnscorableEscalation(req, unconstrainedInput, baseInput, escalationDecision)
		pick, err = r.selectEscalationArm(ctx, req, selectionInput, resolved, constrained)
	}
	if escalationDecision != nil {
		escalationDecision.Constrained = constrained
	}
	return pick, selectionInput, escalationDecision, err
}

func applyUnscorableOverrides(req router.Request, pick SelectionPick, resolved ResolvedCandidates, escalationDecision *escalation.Decision) (string, string, error) {
	selectedArm, selectedGroup := pick.Arm, pick.Group
	if req.ForceCluster != "" {
		override, err := ApplyClusterArmOverridesRequireMatch(req.ClusterArmOverrides, pick.RankedFallback, resolved, selectedArm, req.ForceCluster)
		if err != nil {
			return "", "", err
		}
		return override.RosterID, override.Group, nil
	}
	if len(req.ClusterArmOverrides) == 0 || (escalationDecision != nil && escalationDecision.Constrained) {
		return selectedArm, selectedGroup, nil
	}
	if override := ApplyClusterArmOverrides(req.ClusterArmOverrides, pick.RankedFallback, resolved, selectedArm); override.Applied && override.Constrained {
		return override.RosterID, override.Group, nil
	}
	return selectedArm, selectedGroup, nil
}

func escalationRescueOverrides(overrides map[string][]string, rescueGroups []PreviewGroup, decision *escalation.Decision) map[string][]string {
	if decision == nil || !decision.Constrained {
		return overrides
	}
	groupNames := make([]string, 0, len(rescueGroups))
	for _, group := range rescueGroups {
		groupNames = append(groupNames, group.Group)
	}
	return escalationArmOverrides(overrides, groupNames...)
}
