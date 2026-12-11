package routingpolicy

import (
	"math"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/escalation"
	"weave-os/router/internal/router/sessionpin"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ordinalPin(group string) sessionpin.Pin {
	return sessionpin.Pin{Model: string(catalog.ModelIDClaudeSonnet46), Provider: providers.ProviderAnthropic, PolicyGroup: group}
}

func ordinalFresh(policyGroup, predicted string, probs map[string]float64) router.Decision {
	return router.Decision{Metadata: &router.RoutingMetadata{PolicyGroup: policyGroup, ClassifierPredictedLabel: predicted, ClassifierProbabilities: probs}}
}

func probs(low, medium, high, maximum float64) map[string]float64 {
	return map[string]float64{"low": low, "medium": medium, "high": high, "maximum": maximum}
}

func TestComputeOrdinalTailShadow(t *testing.T) {
	cases := []struct {
		name               string
		pinRaw, cand, pred string
		probs              map[string]float64
		wantPin, wantCand  string
		wantPred           string
		mismatch           bool
		upper              float64
		lowerComputed      bool
		lower              float64
	}{
		{"split upper tail upgrade", "medium", "high", "high", probs(0.05, 0.25, 0.45, 0.25), "medium", "high", "high", false, 0.70, false, 0},
		{"hidden upper tail on same model stay", "medium", "medium", "medium", probs(0.10, 0.35, 0.30, 0.25), "medium", "medium", "medium", false, 0.55, false, 0},
		{"split lower tail downgrade", "high", "medium", "medium", probs(0.30, 0.45, 0.20, 0.05), "high", "medium", "medium", false, 0.05, true, 0.75},
		{"roster fallback mismatch", "high", "medium", "low", probs(0.40, 0.35, 0.20, 0.05), "high", "medium", "low", true, 0.05, true, 0.75},
		{"pin at maximum", "maximum", "high", "high", probs(0.10, 0.20, 0.30, 0.40), "maximum", "high", "high", false, 0.00, true, 0.60},
		{"legacy label normalization", " Balanced ", " EXPLORE ", " EXPLORE ", map[string]float64{" EXPLORE ": 0.40, "Balanced": 0.30, "high": 0.20, "maximum": 0.10}, "medium", "low", "low", false, 0.30, true, 0.40},
		{"missing candidate group with valid pin", "medium", "", "", probs(0.05, 0.25, 0.45, 0.25), "medium", "", "", false, 0.70, false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ComputeOrdinalTailShadow(ordinalPin(tc.pinRaw), ordinalFresh(tc.cand, tc.pred, tc.probs))
			assert.True(t, got.Computed)
			assert.Equal(t, tc.wantPin, got.PinPolicyGroup)
			assert.Equal(t, tc.wantCand, got.CandidatePolicyGroup)
			assert.Equal(t, tc.wantPred, got.ClassifierPredictedLabel)
			assert.Equal(t, tc.mismatch, got.RosterFallbackMismatch)
			assert.Equal(t, tc.lowerComputed, got.LowerTailComputed)
			assert.InDelta(t, tc.upper, got.UpperTailProb, 1e-12)
			assert.InDelta(t, tc.lower, got.CandidateLowerTailProb, 1e-12)
		})
	}
	assert.Equal(t, escalation.Low, normalizeOrdinalGroup("fast"))
}

func TestComputeOrdinalTailShadowRejectsInvalidInputs(t *testing.T) {
	valid := probs(0.05, 0.25, 0.45, 0.25)
	cases := []struct {
		name  string
		pin   sessionpin.Pin
		fresh router.Decision
	}{
		{"empty stay pin model", sessionpin.Pin{PolicyGroup: "medium"}, ordinalFresh("high", "high", valid)},
		{"unknown pin policy group", ordinalPin("mystery"), ordinalFresh("high", "high", valid)},
		{"nil metadata", ordinalPin("medium"), router.Decision{Model: string(catalog.ModelIDClaudeSonnet46)}},
		{"empty probabilities", ordinalPin("medium"), ordinalFresh("high", "high", map[string]float64{})},
		{"nan probability", ordinalPin("medium"), ordinalFresh("high", "high", map[string]float64{"low": math.NaN(), "medium": 1})},
		{"infinite probability", ordinalPin("medium"), ordinalFresh("high", "high", map[string]float64{"low": math.Inf(1), "medium": 1})},
		{"negative probability", ordinalPin("medium"), ordinalFresh("high", "high", map[string]float64{"low": -0.1, "medium": 1.1})},
		{"above one probability", ordinalPin("medium"), ordinalFresh("high", "high", map[string]float64{"low": 1.2, "medium": -0.2})},
		{"unknown probability label", ordinalPin("medium"), ordinalFresh("high", "high", map[string]float64{"low": 0.5, "mystery": 0.5})},
		{"mass below one", ordinalPin("medium"), ordinalFresh("high", "high", map[string]float64{"low": 0.25, "medium": 0.25})},
		{"mass above one", ordinalPin("medium"), ordinalFresh("high", "high", map[string]float64{"low": 0.75, "medium": 0.75})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.False(t, ComputeOrdinalTailShadow(tc.pin, tc.fresh).Computed)
		})
	}
}

func TestComputeOrdinalTailShadowInvariants(t *testing.T) {
	at := func(low, medium, high, maximum float64) OrdinalTailShadow {
		return ComputeOrdinalTailShadow(ordinalPin("medium"), ordinalFresh("medium", "medium", probs(low, medium, high, maximum)))
	}

	dense, split := at(0.05, 0.25, 0.65, 0.05), at(0.05, 0.25, 0.35, 0.35)
	assert.InDelta(t, 0.70, dense.UpperTailProb, 1e-12)
	assert.InDelta(t, dense.UpperTailProb, split.UpperTailProb, 1e-12)

	base, moved := at(0.05, 0.35, 0.30, 0.30), at(0.05, 0.25, 0.40, 0.30)
	assert.InDelta(t, 0.10, moved.UpperTailProb-base.UpperTailProb, 1e-12)

	massByRank, ok := ordinalMassByRank(probs(0.10, 0.20, 0.30, 0.40))
	require.True(t, ok)
	for _, group := range []escalation.Group{escalation.Low, escalation.Medium, escalation.High} {
		rank := escalation.Rank(group)
		assert.InDelta(t, 1.0, sumTailUpTo(massByRank, rank)+sumTailAbove(massByRank, rank), 1e-12)
	}
}
