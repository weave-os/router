package routingpolicy

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/escalation"
	"weave-os/router/internal/router/sessionpin"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ordinalPinModel() string { return string(catalog.ModelIDClaudeSonnet46) }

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
		{name: "split upper tail upgrade", pinRaw: "medium", cand: "high", pred: "high", probs: probs(0.05, 0.25, 0.45, 0.25), wantPin: "medium", wantCand: "high", wantPred: "high", mismatch: false, upper: 0.70, lowerComputed: false, lower: 0},
		{name: "hidden upper tail on same model stay", pinRaw: "medium", cand: "medium", pred: "medium", probs: probs(0.10, 0.35, 0.30, 0.25), wantPin: "medium", wantCand: "medium", wantPred: "medium", mismatch: false, upper: 0.55, lowerComputed: false, lower: 0},
		{name: "split lower tail downgrade", pinRaw: "high", cand: "medium", pred: "medium", probs: probs(0.30, 0.45, 0.20, 0.05), wantPin: "high", wantCand: "medium", wantPred: "medium", mismatch: false, upper: 0.05, lowerComputed: true, lower: 0.75},
		{name: "classifier candidate group mismatch", pinRaw: "high", cand: "medium", pred: "low", probs: probs(0.40, 0.35, 0.20, 0.05), wantPin: "high", wantCand: "medium", wantPred: "low", mismatch: true, upper: 0.05, lowerComputed: true, lower: 0.75},
		{name: "pin at maximum", pinRaw: "maximum", cand: "high", pred: "high", probs: probs(0.10, 0.20, 0.30, 0.40), wantPin: "maximum", wantCand: "high", wantPred: "high", mismatch: false, upper: 0.00, lowerComputed: true, lower: 0.60},
		{name: "legacy label normalization", pinRaw: " Balanced ", cand: " EXPLORE ", pred: " EXPLORE ", probs: map[string]float64{" EXPLORE ": 0.40, "Balanced": 0.30, "high": 0.20, "maximum": 0.10}, wantPin: "medium", wantCand: "low", wantPred: "low", mismatch: false, upper: 0.30, lowerComputed: true, lower: 0.40},
		{name: "missing candidate group with valid pin", pinRaw: "medium", cand: "", pred: "", probs: probs(0.05, 0.25, 0.45, 0.25), wantPin: "medium", wantCand: "", wantPred: "", mismatch: false, upper: 0.70, lowerComputed: false, lower: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ComputeOrdinalTailShadow(ordinalPinModel(), tc.pinRaw, ordinalFresh(tc.cand, tc.pred, tc.probs))
			assert.True(t, got.Computed)
			assert.Equal(t, tc.wantPin, got.PinPolicyGroup)
			assert.Equal(t, tc.wantCand, got.CandidatePolicyGroup)
			assert.Equal(t, tc.wantPred, got.ClassifierPredictedLabel)
			assert.Equal(t, tc.mismatch, got.ClassifierCandidateGroupMismatch)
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
		name     string
		pinModel string
		pinGroup string
		fresh    router.Decision
	}{
		{"empty stay pin model", "", "medium", ordinalFresh("high", "high", valid)},
		{"unknown pin policy group", ordinalPinModel(), "mystery", ordinalFresh("high", "high", valid)},
		{"nil metadata", ordinalPinModel(), "medium", router.Decision{Model: string(catalog.ModelIDClaudeSonnet46)}},
		{"empty probabilities", ordinalPinModel(), "medium", ordinalFresh("high", "high", map[string]float64{})},
		{"nan probability", ordinalPinModel(), "medium", ordinalFresh("high", "high", map[string]float64{"low": math.NaN(), "medium": 1})},
		{"infinite probability", ordinalPinModel(), "medium", ordinalFresh("high", "high", map[string]float64{"low": math.Inf(1), "medium": 1})},
		{"negative probability", ordinalPinModel(), "medium", ordinalFresh("high", "high", map[string]float64{"low": -0.1, "medium": 1.1})},
		{"above one probability", ordinalPinModel(), "medium", ordinalFresh("high", "high", map[string]float64{"low": 1.2})},
		{"unknown probability label", ordinalPinModel(), "medium", ordinalFresh("high", "high", map[string]float64{"low": 0.5, "mystery": 0.5})},
		{"mass below one", ordinalPinModel(), "medium", ordinalFresh("high", "high", map[string]float64{"low": 0.25, "medium": 0.25})},
		{"mass above one", ordinalPinModel(), "medium", ordinalFresh("high", "high", map[string]float64{"low": 0.75, "medium": 0.75})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.False(t, ComputeOrdinalTailShadow(tc.pinModel, tc.pinGroup, tc.fresh).Computed)
		})
	}
}

func TestComputeOrdinalTailShadowInvariants(t *testing.T) {
	at := func(low, medium, high, maximum float64) OrdinalTailShadow {
		return ComputeOrdinalTailShadow(ordinalPinModel(), "medium", ordinalFresh("medium", "medium", probs(low, medium, high, maximum)))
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

func TestOrdinalTailShadowJSONBytes(t *testing.T) {
	t.Run("uncomputed returns nil", func(t *testing.T) {
		raw, err := (OrdinalTailShadow{}).JSONBytes()
		require.NoError(t, err)
		assert.Nil(t, raw)
	})

	t.Run("upgrade omits lower tail probability", func(t *testing.T) {
		shadow := ComputeOrdinalTailShadow(ordinalPinModel(), "medium", ordinalFresh("high", "high", probs(0.05, 0.25, 0.45, 0.25)))
		raw, err := shadow.JSONBytes()
		require.NoError(t, err)
		var decoded map[string]any
		require.NoError(t, json.Unmarshal(raw, &decoded))
		assert.Equal(t, "medium", decoded["pin_policy_group"])
		assert.Equal(t, "high", decoded["candidate_policy_group"])
		assert.Equal(t, "high", decoded["classifier_predicted_label"])
		assert.Equal(t, false, decoded["classifier_candidate_group_mismatch"])
		assert.InDelta(t, 0.70, decoded["upper_tail_prob"], 1e-12)
		assert.Equal(t, false, decoded["candidate_lower_tail_computed"])
		_, hasLower := decoded["candidate_lower_tail_prob"]
		assert.False(t, hasLower)
	})

	t.Run("downgrade preserves lower tail and mismatch", func(t *testing.T) {
		shadow := ComputeOrdinalTailShadow(ordinalPinModel(), "high", ordinalFresh("medium", "low", probs(0.40, 0.35, 0.20, 0.05)))
		raw, err := shadow.JSONBytes()
		require.NoError(t, err)
		var decoded map[string]any
		require.NoError(t, json.Unmarshal(raw, &decoded))
		assert.Equal(t, "high", decoded["pin_policy_group"])
		assert.Equal(t, "medium", decoded["candidate_policy_group"])
		assert.Equal(t, "low", decoded["classifier_predicted_label"])
		assert.Equal(t, true, decoded["classifier_candidate_group_mismatch"])
		assert.InDelta(t, 0.05, decoded["upper_tail_prob"], 1e-12)
		assert.Equal(t, true, decoded["candidate_lower_tail_computed"])
		assert.InDelta(t, 0.75, decoded["candidate_lower_tail_prob"], 1e-12)
	})

	t.Run("downgrade preserves zero lower tail", func(t *testing.T) {
		shadow := ComputeOrdinalTailShadow(ordinalPinModel(), "high", ordinalFresh("low", "high", probs(0.0, 0.10, 0.80, 0.10)))
		raw, err := shadow.JSONBytes()
		require.NoError(t, err)
		var decoded map[string]any
		require.NoError(t, json.Unmarshal(raw, &decoded))
		assert.Equal(t, true, decoded["candidate_lower_tail_computed"])
		lower, hasLower := decoded["candidate_lower_tail_prob"]
		require.True(t, hasLower)
		assert.InDelta(t, 0.0, lower, 1e-12)
	})
}

type stubCostGate struct {
	continuity.CostGate
	stayPin sessionpin.Pin
}

func (s stubCostGate) StayPin(continuity.CostGateConfig, router.Request, sessionpin.Pin, sessionpin.Pin, time.Time) (sessionpin.Pin, bool) {
	return s.stayPin, s.stayPin.Model != ""
}

func (s stubCostGate) Serve(_ continuity.CostGateConfig, input continuity.CostGateInput, _ string) continuity.CostGateServe {
	return continuity.CostGateServe{Decision: input.Fresh}
}

type stubFacts struct {
	continuity.DecisionFacts
	pinPolicyGroup string
}

func (s stubFacts) PinStateOf(sessionpin.Pin) continuity.PinState {
	return continuity.PinState{PolicyGroup: s.pinPolicyGroup}
}

func TestServeCostGatePopulatesOrdinalTailShadow(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	stayPin := sessionpin.Pin{
		Model:           string(catalog.ModelIDClaudeSonnet46),
		Provider:        providers.ProviderAnthropic,
		LastTurnEndedAt: now.Add(-20 * time.Second),
	}
	turn := SessionTurn{
		Ports: continuity.StrategyPorts{
			CostGate: stubCostGate{stayPin: stayPin},
			Facts:    stubFacts{pinPolicyGroup: "medium"},
		},
		Now:      func() time.Time { return now },
		PinFound: true,
		Pin:      stayPin,
		Fresh: router.Decision{
			Model:    string(catalog.ModelIDClaudeOpus48),
			Provider: providers.ProviderAnthropic,
			Metadata: &router.RoutingMetadata{
				PolicyGroup:              "high",
				ClassifierPredictedLabel: "high",
				ClassifierProbabilities:  probs(0.05, 0.25, 0.45, 0.25),
			},
		},
		PlannerTokens: 20_000,
	}

	var res TurnRoute
	got := turn.serveCostGate(t.Context(), &res)
	shadow := got.OrdinalTailShadow()
	require.True(t, shadow.Computed)
	assert.Equal(t, "medium", shadow.PinPolicyGroup)
	assert.Equal(t, "high", shadow.CandidatePolicyGroup)
	assert.Equal(t, "high", shadow.ClassifierPredictedLabel)
	assert.False(t, shadow.ClassifierCandidateGroupMismatch)
	assert.InDelta(t, 0.70, shadow.UpperTailProb, 1e-12)
	assert.False(t, shadow.LowerTailComputed)
}
