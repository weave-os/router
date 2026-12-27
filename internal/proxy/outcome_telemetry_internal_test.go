package proxy

import (
	"testing"
	"weave-os/router/internal/routingpolicy"

	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/telemetry/turnrecord"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/require"
)

func TestServedGroupTelemetryKeepsFreshRecommendationSeparate(t *testing.T) {
	params := turnrecord.InsertTelemetryParams{SelectionTrace: []byte(`{"selected_group":"maximum","selected_arm":"sol"}`)}
	routed := routingpolicy.TurnRoute{Decision: router.Decision{Model: "luna"}, PinModel: "luna", PinPolicyGroup: "low", StickyHit: true}
	applyServedGroupTelemetry(hmm.ServingPorts(), t.Context(), &params, routed, router.Decision{Model: "luna"})
	require.JSONEq(t, `{"selected_group":"maximum","selected_arm":"sol","served_group":"low"}`, string(params.SelectionTrace))

	applyServedGroupTelemetry(hmm.ServingPorts(), t.Context(), &params, routed, router.Decision{Model: "astra"})
	require.JSONEq(t, `{"selected_group":"maximum","selected_arm":"sol","served_group":""}`, string(params.SelectionTrace), "a rescue model must not inherit the original selection group")

	routed.StickyHit = false
	applyServedGroupTelemetry(hmm.ServingPorts(), t.Context(), &params, routed, router.Decision{Model: "luna"})
	require.JSONEq(t, `{"selected_group":"maximum","selected_arm":"sol","served_group":""}`, string(params.SelectionTrace), "an unclassified fresh decision must not inherit historical pin evidence")

	routed.StickyHit = true
	routed.Decision.Reason = translate.ReasonUserForceModel
	applyServedGroupTelemetry(hmm.ServingPorts(), t.Context(), &params, routed, router.Decision{Model: "luna"})
	require.JSONEq(t, `{"selected_group":"maximum","selected_arm":"sol","served_group":""}`, string(params.SelectionTrace), "explicit force-model decisions have no automatic complexity selection")
}

func TestLatestToolOutcomeCoverageDistinguishesEmptyAndUnsupported(t *testing.T) {
	anthropic, err := translate.ParseAnthropic([]byte(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hello"}]}`))
	require.NoError(t, err)
	require.JSONEq(t, `{}`, string(latestToolCallCountsJSON(anthropic)))

	openai, err := translate.ParseOpenAI([]byte(`{"model":"gpt-6-sol","messages":[{"role":"user","content":"hello"}]}`))
	require.NoError(t, err)
	require.Nil(t, latestToolCallCountsJSON(openai), "missing tool-error semantics must not appear as zero errors")
}

func TestApplyOrdinalTailShadowTelemetry(t *testing.T) {
	params := turnrecord.InsertTelemetryParams{}
	applyOrdinalTailShadowTelemetry(t.Context(), &params, routingpolicy.TurnRoute{})
	require.Nil(t, params.OrdinalTailShadow)

	var routed routingpolicy.TurnRoute
	routed.SetOrdinalTailShadow(routingpolicy.ComputeOrdinalTailShadow(
		"claude-sonnet-4-6",
		"high",
		router.Decision{Metadata: &router.RoutingMetadata{
			PolicyGroup:              "medium",
			ClassifierPredictedLabel: "low",
			ClassifierProbabilities:  map[string]float64{"low": 0.40, "medium": 0.35, "high": 0.20, "maximum": 0.05},
		}},
	))
	applyOrdinalTailShadowTelemetry(t.Context(), &params, routed)
	require.JSONEq(t, `{
		"pin_policy_group": "high",
		"candidate_policy_group": "medium",
		"classifier_predicted_label": "low",
		"classifier_candidate_group_mismatch": true,
		"upper_tail_prob": 0.05,
		"candidate_lower_tail_computed": true,
		"candidate_lower_tail_prob": 0.75
	}`, string(params.OrdinalTailShadow))
}
