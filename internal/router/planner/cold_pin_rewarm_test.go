package planner

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/router/catalog"
)

// A cold pin is rebuilt on its first turn and reused after, so only that turn pays the write
// premium. Pricing every remaining turn as uncached flips the switch decision.
func TestCorrectedEVColdPinRewarms(t *testing.T) {
	pin := catalog.Pricing{InputUSDPer1M: 0.20, OutputUSDPer1M: 0.99, CacheReadMultiplier: 0.03, CacheWriteMultiplier: 1.25}
	in := Inputs{
		EstimatedInputTokens:  100_000,
		CacheablePrefixTokens: 95_000,
		CachePrefixKnown:      true,
		PriorOutputTokens:     1_000,
		PinCacheCold:          true,
	}
	cfg := EVConfig{ExpectedRemainingTurns: 3, ThresholdUSD: 0.001}

	cases := []struct {
		name  string
		fresh catalog.Pricing
		// net = N*(W_pin-W_fresh) + (C_pin-W_pin) - (C_fresh-W_fresh), with W the warm and C the
		// first-write cost of one request; worked by hand from the per-million prices above.
		wantNet float64
	}{
		{"qwen", catalog.Pricing{InputUSDPer1M: 0.15, OutputUSDPer1M: 1.20, CacheReadMultiplier: 0.50, CacheWriteMultiplier: 1.25}, -0.0070525},
		{"gemma", catalog.Pricing{InputUSDPer1M: 0.20, OutputUSDPer1M: 0.40, CacheReadMultiplier: 0.50, CacheWriteMultiplier: 1.25}, -0.016090},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			savings, eviction := correctedEV(pin, tc.fresh, in, cfg)
			assert.InDelta(t, tc.wantNet, savings-eviction, 1e-9)
			assert.Less(t, savings-eviction, cfg.ThresholdUSD, "switching to the dearer-to-rewarm model must not clear the threshold")
		})
	}
}

// With nothing cacheable there is no rebuild premium, so cold and warm agree.
func TestCorrectedEVColdPinWithoutPrefixMatchesWarm(t *testing.T) {
	pin := catalog.Pricing{InputUSDPer1M: 5, OutputUSDPer1M: 25, CacheReadMultiplier: 0.10}
	fresh := catalog.Pricing{InputUSDPer1M: 1, OutputUSDPer1M: 5, CacheReadMultiplier: 0.10}
	in := Inputs{EstimatedInputTokens: 200_000, CachePrefixKnown: true, PriorOutputTokens: 1_200}
	cfg := EVConfig{ExpectedRemainingTurns: 3}

	warmSavings, _ := correctedEV(pin, fresh, in, cfg)
	in.PinCacheCold = true
	coldSavings, coldEviction := correctedEV(pin, fresh, in, cfg)

	assert.InDelta(t, warmSavings, coldSavings, 1e-12)
	assert.Zero(t, coldEviction)
}
