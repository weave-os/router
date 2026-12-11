package hmm

import (
	"strings"
	"time"

	"weave-os/router/internal/router/continuity"

	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/escalation"
	"weave-os/router/internal/router/planner"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
)

type CostGate continuity.CostGateConfig

type CostGateInput = continuity.CostGateInput

const HistoryReason = "hmm_history"

const DefaultUpgradeConfidenceThreshold = continuity.DefaultUpgradeConfidenceThreshold

const DefaultDowngradeHysteresisTurns = continuity.DefaultDowngradeHysteresisTurns

const (
	ReasonConfidentUpgrade       = "hmm_confident_upgrade"
	ReasonUpgradeConfidenceLow   = "hmm_upgrade_confidence_low"
	ReasonDowngradeConfidenceLow = "hmm_downgrade_confidence_low"
	ReasonDowngradeHysteresis    = "hmm_downgrade_hysteresis"
	ReasonPhaseChange            = "hmm_phase_change"
)

const downgradeExpectedRemainingTurns = 2

func (g CostGate) Decide(input CostGateInput) (sessionpin.Pin, planner.Decision, bool) {
	stayPin, ok := g.StayPin(input.Request, input.ActivePin, input.HMMHistory, input.Now)
	if !ok {
		return stayPin, planner.Decision{Outcome: planner.OutcomeSwitch, Reason: planner.ReasonNoPin}, false
	}
	phaseChanged := IsToolExecutionReason(stayPin.Reason) != IsToolExecutionReason(input.Fresh.Reason)

	freshIsUpgrade := FreshIsUpgrade(stayPin, input.Fresh, input.EstimatedInputTokens)
	isDowngrade := stayPin.Model != input.Fresh.Model && !freshIsUpgrade

	cfg := input.Planner
	cfg.TierUpgradeEnabled = false
	if isDowngrade && cfg.ExpectedRemainingTurns > downgradeExpectedRemainingTurns {
		cfg.ExpectedRemainingTurns = downgradeExpectedRemainingTurns
	}
	stayPrefix, stayPrefixKnown := routingpolicy.CacheablePrefixTokens(stayPin, input.EstimatedInputTokens, input.PrefixBroken)
	plan := planner.Decide(planner.Inputs{
		Pin:                   stayPin,
		Fresh:                 input.Fresh,
		EstimatedInputTokens:  input.EstimatedInputTokens,
		CacheablePrefixTokens: stayPrefix,
		CachePrefixKnown:      stayPrefixKnown,
		PriorOutputTokens:     stayPin.LastOutputTokens,
		AvailableModels:       g.AvailableModels,
		PinCacheCold:          routingpolicy.PinCacheCold(stayPin, input.PrefixBroken, input.Now),
	}, cfg)

	if phaseChanged && freshIsUpgrade {
		plan.Outcome = planner.OutcomeSwitch
		plan.Reason = ReasonPhaseChange
	} else if freshIsUpgrade {
		confidence, ok := DecisionConfidence(input.Fresh)
		if ok && confidence >= g.UpgradeConfidenceThreshold {
			plan.Outcome = planner.OutcomeSwitch
			plan.Reason = ReasonConfidentUpgrade
		} else if plan.Outcome != planner.OutcomeSwitch {
			plan.Outcome = planner.OutcomeStay
			plan.Reason = ReasonUpgradeConfidenceLow
		}
	} else if isDowngrade {
		verdict := g.downgradeVerdict(stayPin, input.Fresh, input.EstimatedInputTokens)
		switch verdict.Hold {
		case continuity.AuthoritativeHoldDowngradeConfidenceLow:
			plan.Outcome = planner.OutcomeStay
			plan.Reason = ReasonDowngradeConfidenceLow
		case continuity.AuthoritativeHoldDowngradeHysteresis:
			plan.Outcome = planner.OutcomeStay
			plan.Reason = ReasonDowngradeHysteresis
		case continuity.AuthoritativeServe, continuity.AuthoritativeHoldUpgradeConfidenceLow:
		}
	}

	if phaseChanged && plan.Outcome == planner.OutcomeSwitch && plan.Reason == planner.ReasonEVPositive {
		plan.Reason = ReasonPhaseChange
	}

	return stayPin, plan, plan.Outcome == planner.OutcomeStay && stayPin.Model != input.Fresh.Model
}

func (g CostGate) downgradeVerdict(stayPin sessionpin.Pin, fresh router.Decision, inputTokens int) continuity.AuthoritativeVerdict {
	return AuthoritativeGuards{
		ConfidenceThreshold: g.UpgradeConfidenceThreshold,
		DowngradeGate:       g.DowngradeGate,
		HysteresisTurns:     g.DowngradeHysteresisTurns,
	}.Judge(stayPin, true, fresh, inputTokens)
}

func (g CostGate) Serve(input CostGateInput, priorServedModel string) continuity.CostGateServe {
	stayPin, plan, sticky := g.Decide(input)
	served := continuity.CostGateServe{Decision: input.Fresh, Planner: plan, Sticky: sticky, StayModel: stayPin.Model, PinTier: costGatePinTier(plan, sticky)}
	served.UpgradeConfidence, served.UpgradeConfidenceLow = g.upgradeConfidence(stayPin, input.Fresh)
	served.DowngradeConfidence, served.DowngradeConfidenceLow = g.downgradeConfidence(input.Fresh)
	if sticky {
		served.Decision = stayPin.Decision()
		if verdict := g.downgradeVerdict(stayPin, input.Fresh, input.EstimatedInputTokens); verdict.Downgrade {
			served.DowngradeVotes = verdict.DowngradeVotes
		}
	}
	if held := EffortHysteresisHold(input.Fresh, priorServedModel, served.Decision.Model, served.Decision.Effort); held != "" {
		served.ChallengerEffort, served.HeldEffort = served.Decision.Effort, held
		served.Decision.Effort = held
		served.Planner.Reason = AppendEffortHysteresisReason(served.Planner.Reason)
	}
	return served
}

func (g CostGate) downgradeConfidence(fresh router.Decision) (float64, bool) {
	confidence, ok := DecisionConfidence(fresh)
	if !g.DowngradeGate || !ok {
		return confidence, false
	}
	return confidence, confidence < g.UpgradeConfidenceThreshold
}

func (g CostGate) upgradeConfidence(stayPin sessionpin.Pin, fresh router.Decision) (float64, bool) {
	confidence, ok := DecisionConfidence(fresh)
	if IsToolExecutionReason(stayPin.Reason) != IsToolExecutionReason(fresh.Reason) {
		return confidence, false
	}
	return confidence, !ok || confidence < g.UpgradeConfidenceThreshold
}

func costGatePinTier(plan planner.Decision, sticky bool) string {
	switch {
	case sticky:
		return "hmm_ev_stay_" + plan.Reason
	case plan.Outcome == planner.OutcomeStay && plan.Evaluated():
		return "hmm_ev_same_" + plan.Reason
	case plan.EvaluatedAgainstPin():
		return "hmm_ev_switch_" + plan.Reason
	default:
		return "hmm_fresh_unpinned"
	}
}

func (g CostGate) StayPin(req router.Request, activePin sessionpin.Pin, hmmHistory sessionpin.Pin, now time.Time) (sessionpin.Pin, bool) {
	var (
		best sessionpin.Pin
		ok   bool
	)
	if !IsPinReason(activePin.Reason) {
		activePin = sessionpin.Pin{}
	}
	for _, candidate := range []sessionpin.Pin{activePin, hmmHistory} {
		normalized, candidateOK := g.NormalizeStayPin(req, candidate, now)
		if !candidateOK {
			continue
		}
		if !ok || normalized.LastTurnEndedAt.After(best.LastTurnEndedAt) {
			best = normalized
			ok = true
		}
	}
	return best, ok
}

func (g CostGate) NormalizeStayPin(req router.Request, p sessionpin.Pin, now time.Time) (sessionpin.Pin, bool) {
	served := p.LastServedModel
	if served == "" {
		served = p.Model
	}
	effort, model := routingpolicy.StripEffortSuffix(served)
	if model == "" {
		return sessionpin.Pin{}, false
	}
	if p.LastTurnEndedAt.IsZero() {
		return sessionpin.Pin{}, false
	}
	if !p.PinnedUntil.IsZero() && !p.PinnedUntil.After(now) {
		return sessionpin.Pin{}, false
	}
	if candidates.MaxedOutServedModel(p) != "" {
		return sessionpin.Pin{}, false
	}
	if requestExcludes(req, model) {
		return sessionpin.Pin{}, false
	}
	if candidates.AutomaticallyDisabled(req, model) {
		return sessionpin.Pin{}, false
	}
	if g.AvailableModels != nil {
		if _, available := g.AvailableModels[model]; !available {
			return sessionpin.Pin{}, false
		}
	}
	if req.HasImages && (!catalog.AcceptsImages(model) ||
		req.ImageCount > 0 && !catalog.AcceptsImageCount(model, req.ImageCount, req.EnabledProviders)) {
		return sessionpin.Pin{}, false
	}
	p.Model = model
	if effort != "" {
		p.Effort = effort
	}
	providerSet := req.EnabledProviders
	if providerSet == nil {
		providerSet = g.RegisteredProviders()
	}
	preference := catalog.PreferredProviderFor(model, req.PreferredProvider, req.PlanProviders)
	binding, ok := catalog.ResolveBindingWithCustomPreferring(model, providerSet, req.CustomBindings, preference)
	if !ok {
		return sessionpin.Pin{}, false
	}
	if _, enabled := providerSet[p.Provider]; enabled && !preference.Plan(binding.Provider) {
		if _, valid := catalog.ResolveBindingWithCustomPreferring(model, map[string]struct{}{p.Provider: {}}, req.CustomBindings, preference); valid {
			return p, true
		}
	}
	if p.Provider != "" && p.Provider != binding.Provider {
		// The cached prefix lives on the provider that served the last
		// turn. A pin rebound to a different binding prices cold there:
		// no cache-read share, and no warmth window inherited from the
		// serving binding's retention. Backdating past the new binding's
		// cache window keeps the pin evaluable (a zero LastTurnEndedAt
		// reads as no prior usage) while pricing it cold.
		p.LastCachedReadTokens, p.LastCachedWriteTokens = 0, 0
		p.LastTurnEndedAt = now.Add(-catalog.PromptCacheTTL(binding.Provider, p.Model) - time.Second)
	}
	p.Provider = binding.Provider
	return p, true
}

func IsPinReason(reason string) bool {
	return reason == HistoryReason ||
		strings.HasPrefix(strings.TrimSpace(reason), "hmm_policy")
}

func IsToolExecutionReason(reason string) bool {
	return strings.HasPrefix(strings.TrimSpace(reason), "hmm_policy:tool_execution")
}

func DecisionConfidence(dec router.Decision) (float64, bool) {
	if dec.Metadata == nil {
		return 0, false
	}
	confidence := float64(dec.Metadata.ChosenScore)
	if confidence <= 0 {
		return 0, false
	}
	return confidence, true
}

func FreshIsMoreExpensive(stayPin sessionpin.Pin, freshPick router.Decision, inputTokens int) bool {
	stay, okStay := routingpolicy.HMMEffectiveInputUSDPer1M(stayPin.Provider, stayPin.Model, inputTokens)
	fresh, okFresh := routingpolicy.HMMEffectiveInputUSDPer1M(freshPick.Provider, freshPick.Model, inputTokens)
	return okStay && okFresh && fresh > stay
}

func FreshIsUpgrade(stayPin sessionpin.Pin, fresh router.Decision, inputTokens int) bool {
	if stayPin.Model == fresh.Model {
		return false
	}
	if FreshIsMoreExpensive(stayPin, fresh, inputTokens) {
		return true
	}
	if catalog.IsTierUpgrade(stayPin.Model, fresh.Model) {
		return true
	}
	return freshIsHigherPolicyGroup(stayPin, fresh)
}

func freshIsHigherPolicyGroup(stayPin sessionpin.Pin, fresh router.Decision) bool {
	pinGroup := escalation.Group(stayPin.PolicyGroup)
	freshGroup := escalation.Group(routingpolicy.DecisionPolicyGroup(fresh))
	return escalation.Rank(pinGroup) >= 0 && escalation.Rank(freshGroup) > escalation.Rank(pinGroup)
}

func requestExcludes(req router.Request, model string) bool {
	if _, excluded := req.Candidates.ExcludedModels[model]; excluded {
		return true
	}
	_, allowed := req.Candidates.AllowedModels[model]
	return req.Candidates.AllowedModels != nil && !allowed
}
