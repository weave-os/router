package billing_test

import (
	"math"
	"testing"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/router/catalog"

	"github.com/stretchr/testify/assert"
)

// Regression: a client-supplied max_tokens large enough to overflow the
// float-to-int64 conversion produced a negative micros value, which the
// minimum clamp turned into a 1-micro reservation. A request that asked for
// an absurd output budget then reserved essentially nothing, so concurrent
// turns could overshoot the org cap by their full cost.
func TestEstimateOrgMonthlySpendBoundMicros_HugeMaxTokensDoesNotCollapse(t *testing.T) {
	for _, maxTokens := range []int{
		math.MaxInt64,
		math.MaxInt64 / 2,
		1_000_000_000_000_000_000,
		9_000_000_000_000_000_000,
	} {
		bound := billing.EstimateOrgMonthlySpendBoundMicros("unknown-model", maxTokens, 0)
		assert.Greater(t, bound, int64(1), "max_tokens=%d must not collapse to the 1-micro floor", maxTokens)
		assert.Positive(t, bound, "max_tokens=%d must produce a positive bound", maxTokens)
	}
}

// Regression: the overflow wrapped to a negative int64 on amd64 while it
// saturated to the maximum on arm64, so the bound was platform-dependent. An
// absurd max_tokens must land on the same bounded value everywhere: the cost
// of the largest output request the bound admits, and no more.
func TestEstimateOrgMonthlySpendBoundMicros_AbsurdMaxTokensIsClampedNotWrapped(t *testing.T) {
	absurd := billing.EstimateOrgMonthlySpendBoundMicros("unknown-model", math.MaxInt64, 0)
	clamped := billing.EstimateOrgMonthlySpendBoundMicros("unknown-model", billing.MaxOutputTokenBound, 0)
	assert.Equal(t, clamped, absurd)
	assert.Less(t, absurd, int64(math.MaxInt64), "the bound must not saturate to the int64 maximum")
}

// Regression: the same overflow wrapped to a negative int64 on amd64 while it
// saturated on arm64, so the bound was platform-dependent. The clamped bound
// must be the same everywhere and must stay inside what the clamps allow.
func TestEstimateOrgMonthlySpendBoundMicros_OverflowIsBounded(t *testing.T) {
	bound := billing.EstimateOrgMonthlySpendBoundMicros("unknown-model", math.MaxInt64, math.MaxInt32)
	clamped := billing.EstimateOrgMonthlySpendBoundMicros("unknown-model", billing.MaxOutputTokenBound, math.MaxInt32)
	assert.Equal(t, clamped, bound)
	assert.Positive(t, bound)
}

// Regression: the bound is priced at the model's worst provider rate, because
// a fast-mode provider binding can charge twice the primary rate for the same
// model. Pricing at the primary rate under-reserved those turns.
func TestEstimateOrgMonthlySpendBoundMicros_UsesWorstProviderRate(t *testing.T) {
	const model = "claude-mythos-5-2"
	_, worstOut, ok := catalog.WorstCasePricingFor(model)
	assert.True(t, ok)
	bound := billing.EstimateOrgMonthlySpendBoundMicros(model, 1000, 0)
	expected := int64(math.Round(1000 * worstOut / 1e6 * 1_000_000))
	assert.GreaterOrEqual(t, bound, expected)
}

// Regression: the bound must never exceed what the served turn can cost, so
// the catalog output ceiling caps the client's requested output tokens.
func TestEstimateOrgMonthlySpendBoundMicros_ClientMaxTokensCappedByCatalogCeiling(t *testing.T) {
	capped := billing.EstimateOrgMonthlySpendBoundMicros("minimax/minimax-m4", 10_000_000, 0)
	uncapped := billing.EstimateOrgMonthlySpendBoundMicros("minimax/minimax-m4", 262_144, 0)
	assert.Equal(t, uncapped, capped)
}
