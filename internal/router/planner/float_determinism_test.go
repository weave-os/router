package planner_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/planner"
)

// These values are what IEEE-754 double arithmetic gives when every
// multiply and add is rounded on its own, which is what amd64 does and what
// the committed golden traces record. Go may fuse x*y+z into one FMA
// instruction on arm64, which rounds once and drifts in the last bits; the
// planner must give the same answer on every architecture so routing and
// telemetry do not depend on the machine.
func TestPlannerArithmeticIsIdenticalAcrossArchitectures(t *testing.T) {
	t.Run("legacy expected savings", func(t *testing.T) {
		in := correctedInputs("claude-haiku-4-5", "claude-sonnet-4-5", 5, 0, 0, false)
		d := planner.Decide(in, legacyCfg(3))
		assertBitsEqual(t, -3.0000000000000005e-06, d.ExpectedSavingsUSD)
	})
	t.Run("corrected per-turn gain and switch cost", func(t *testing.T) {
		pin := catalog.Pricing{InputUSDPer1M: 1, OutputUSDPer1M: 5, CacheReadMultiplier: 0.1, CacheWriteMultiplier: 1.25}
		fresh := catalog.Pricing{InputUSDPer1M: 3, OutputUSDPer1M: 15, CacheReadMultiplier: 0.1, CacheWriteMultiplier: 1.25}
		gain, switchCost := planner.CorrectedTermsForTest(pin, fresh, 5, 0.6, 7, false)
		assertBitsEqual(t, -7.46e-05, gain)
		assertBitsEqual(t, 1.035e-05, switchCost)
	})
}

func assertBitsEqual(t *testing.T, want, got float64) {
	t.Helper()
	assert.Equal(t, math.Float64bits(want), math.Float64bits(got), "want %v, got %v", want, got)
}
