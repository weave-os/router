package proxy

import (
	"context"

	"weave-os/router/internal/router"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/planner"
)

func hmmCostGatedDecision(ctx context.Context, s *Service, input continuity.CostGateInput) (router.Decision, planner.Decision, bool, string) {
	input.Planner = plannerConfigFor(ctx, s.continuityConfig.Planner)
	input.Now = s.clock.Now()
	stayPin, plan, sticky := s.strategyPorts.CostGate.Decide(hmmCostGateFor(s), input)
	if !sticky {
		return input.Fresh, plan, false, stayPin.Model
	}
	return stayPin.Decision(), plan, true, stayPin.Model
}
