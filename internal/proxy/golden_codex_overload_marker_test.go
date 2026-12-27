package proxy_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

// goldenCodexOverloadedSiblingScenario pins a routed model whose every seat
// returns an overload: the turn moves to a same-plan alternative, and the
// notice blames the overload, not missing subscription capacity.
func goldenCodexOverloadedSiblingScenario() goldenScenario {
	request := goldenCodexPoolRequest(goldenAutoChatBody, "seat-a", "seat-b")
	request.headers = goldenCodexHeaders
	request.decorateContext = chainCtx(goldenSubscriptionOnlyCtx, request.decorateContext)
	return goldenScenario{
		name: ingressOpenAI + "_stream_subscription_alternative_after_every_seat_overloaded", ingress: ingressOpenAI,
		decisions: []router.Decision{goldenCodexAlternativeDecision},
		upstreams: map[string][]goldenStep{providers.ProviderOpenAI: {
			goldenUpstreamError(http.StatusBadGateway, goldenCodexOverloadBody),
			goldenUpstreamError(http.StatusBadGateway, goldenCodexOverloadBody),
			goldenResponsesOK("on alternative model")}},
		requests:  []goldenRequest{request},
		configure: withGoldenCodexPool("seat-a", "seat-b"),
	}
}

func TestOverloadedSeatsAreNotCalledOutOfCapacity(t *testing.T) {
	t.Parallel()
	sc := goldenCodexOverloadedSiblingScenario()
	h := newGoldenHarness(t, sc)
	trace := h.serve(t, sc.ingress, sc.requests[0])
	require.Equal(t, http.StatusOK, trace.Response.Status, "response: %+v", trace.Response.Body)
	encoded, err := json.Marshal(trace.Response.Events)
	require.NoError(t, err)
	require.Contains(t, string(encoded), "switched after "+goldenCodexModel+" was overloaded")
	require.NotContains(t, string(encoded), "no subscription capacity")
}
