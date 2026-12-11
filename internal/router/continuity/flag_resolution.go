package continuity

import (
	"context"

	"weave-os/router/internal/flags"
)

func (c Config) ResolvePlannerEnabled(ctx context.Context) bool {
	return flags.BoolOr(ctx, flags.KeyPlannerEnabled, c.PlannerEnabled)
}

func (c Config) ResolveScoreToolResultTurns(ctx context.Context) bool {
	return flags.BoolOr(ctx, flags.KeyScoreToolResultTurns, c.ScoreToolResultTurns)
}

func (c AuthoritativeConfig) ResolveAuthoritativeDowngradeGate(ctx context.Context) bool {
	return flags.BoolOr(ctx, flags.KeyAuthoritativeDowngradeGate, c.DowngradeGate)
}

func (c AuthoritativeConfig) ResolveHMMDowngradeHysteresisTurns(ctx context.Context) int {
	return flags.IntOr(ctx, flags.KeyHMMDowngradeHysteresisTurns, c.DowngradeHysteresisTurns)
}
