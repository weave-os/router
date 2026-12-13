package routingpolicy

import (
	"encoding/json"
	"math"
	"strings"

	"weave-os/router/internal/router"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/escalation"
	"weave-os/router/internal/router/escalation/floor"
	"weave-os/router/internal/router/planner"
)

type OrdinalTailShadow struct {
	Computed                         bool
	PinPolicyGroup                   string
	CandidatePolicyGroup             string
	ClassifierPredictedLabel         string
	ClassifierCandidateGroupMismatch bool
	UpperTailProb                    float64
	LowerTailComputed                bool
	CandidateLowerTailProb           float64
}

func normalizeOrdinalGroup(raw string) escalation.Group {
	group := escalation.Group(strings.ToLower(strings.TrimSpace(raw)))
	switch group {
	case "fast", "explore":
		return escalation.Low
	case "balanced":
		return escalation.Medium
	}
	if rank := escalation.Rank(group); rank >= 0 && rank < 4 {
		return group
	}
	return ""
}

func ordinalMassByRank(probs map[string]float64) ([4]float64, bool) {
	var massByRank [4]float64
	if len(probs) == 0 {
		return massByRank, false
	}
	totalMass := 0.0
	for rawLabel, p := range probs {
		if math.IsNaN(p) || math.IsInf(p, 0) || p < 0 || p > 1 {
			return [4]float64{}, false
		}
		rank := escalation.Rank(normalizeOrdinalGroup(rawLabel))
		if rank < 0 {
			return [4]float64{}, false
		}
		massByRank[rank] += p
		totalMass += p
	}
	if totalMass <= 0 || math.Abs(totalMass-1) > 1e-5 {
		return [4]float64{}, false
	}
	for rank := range massByRank {
		massByRank[rank] /= totalMass
	}
	return massByRank, true
}

func clampUnit(v float64) float64 {
	return min(1, max(0, v))
}

func sumTailAbove(massByRank [4]float64, rank int) float64 {
	total := 0.0
	for r := rank + 1; r < len(massByRank); r++ {
		total += massByRank[r]
	}
	return clampUnit(total)
}

func sumTailUpTo(massByRank [4]float64, rank int) float64 {
	total := 0.0
	for r := 0; r <= rank; r++ {
		total += massByRank[r]
	}
	return clampUnit(total)
}

func ComputeOrdinalTailShadow(stayPinModel, pinPolicyGroup string, fresh router.Decision) OrdinalTailShadow {
	if stayPinModel == "" || fresh.Metadata == nil {
		return OrdinalTailShadow{}
	}
	pinGroup := normalizeOrdinalGroup(pinPolicyGroup)
	pinRank := escalation.Rank(pinGroup)
	if pinRank < 0 {
		return OrdinalTailShadow{}
	}
	massByRank, ok := ordinalMassByRank(fresh.Metadata.ClassifierProbabilities)
	if !ok {
		return OrdinalTailShadow{}
	}
	upperTail := sumTailAbove(massByRank, pinRank)
	candGroup := normalizeOrdinalGroup(DecisionPolicyGroup(fresh))
	candRank := escalation.Rank(candGroup)
	predictedGroup := normalizeOrdinalGroup(fresh.Metadata.ClassifierPredictedLabel)
	classifierCandidateGroupMismatch := candGroup != "" && predictedGroup != "" && candGroup != predictedGroup
	lowerComputed := candRank >= 0 && candRank < pinRank
	lowerTail := 0.0
	if lowerComputed {
		lowerTail = sumTailUpTo(massByRank, candRank)
	}
	return OrdinalTailShadow{
		Computed:                         true,
		PinPolicyGroup:                   string(pinGroup),
		CandidatePolicyGroup:             string(candGroup),
		ClassifierPredictedLabel:         string(predictedGroup),
		ClassifierCandidateGroupMismatch: classifierCandidateGroupMismatch,
		UpperTailProb:                    upperTail,
		LowerTailComputed:                lowerComputed,
		CandidateLowerTailProb:           lowerTail,
	}
}

type ordinalTailShadowJSON struct {
	PinPolicyGroup                   string   `json:"pin_policy_group"`
	CandidatePolicyGroup             string   `json:"candidate_policy_group"`
	ClassifierPredictedLabel         string   `json:"classifier_predicted_label"`
	ClassifierCandidateGroupMismatch bool     `json:"classifier_candidate_group_mismatch"`
	UpperTailProb                    float64  `json:"upper_tail_prob"`
	CandidateLowerTailComputed       bool     `json:"candidate_lower_tail_computed"`
	CandidateLowerTailProb           *float64 `json:"candidate_lower_tail_prob,omitempty"`
}

func (s OrdinalTailShadow) JSONBytes() ([]byte, error) {
	if !s.Computed {
		return nil, nil
	}
	payload := ordinalTailShadowJSON{
		PinPolicyGroup:                   s.PinPolicyGroup,
		CandidatePolicyGroup:             s.CandidatePolicyGroup,
		ClassifierPredictedLabel:         s.ClassifierPredictedLabel,
		ClassifierCandidateGroupMismatch: s.ClassifierCandidateGroupMismatch,
		UpperTailProb:                    s.UpperTailProb,
		CandidateLowerTailComputed:       s.LowerTailComputed,
	}
	if s.LowerTailComputed {
		lower := s.CandidateLowerTailProb
		payload.CandidateLowerTailProb = &lower
	}
	return json.Marshal(payload)
}

func (r *TurnRoute) RestoreOrdinalTailShadow(ports continuity.StrategyPorts) {
	if floor.RoutingApplied(r.Fresh) || !ports.Ownership.IsDecision(r.Fresh) ||
		r.PlannerDecision.Reason == "" || r.PlannerDecision.Reason == planner.ReasonNoPin {
		return
	}
	r.ordinalTailShadow = ComputeOrdinalTailShadow(r.PinModel, r.PinPolicyGroup, r.Fresh)
}
