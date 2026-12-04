package proxy_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

const (
	goldenLongOutputModel = "inclusionai/ling-3.0-flash"
	goldenLongOutputLimit = 32_768
)

const goldenCodexNoOutputLimitTurn = `{"model":"auto","stream":true,` +
	`"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"write every file of the site"}]}]}`

// goldenDefaultOutputTokenScenarios pin a Codex turn that sends no output
// limit: the dispatched body asks for the served model's full output limit so
// long file-writing turns are not cut short.
func goldenDefaultOutputTokenScenarios() []goldenScenario {
	return []goldenScenario{{
		name: ingressResponses + "_stream_codex_no_output_limit_uses_model_output_limit", ingress: ingressResponses,
		decisions: []router.Decision{decision(providers.ProviderDeepInfra, goldenLongOutputModel)},
		upstreams: map[string][]goldenStep{providers.ProviderDeepInfra: {compatOKWithModel(true, goldenLongOutputModel, "wrote the site")}},
		requests:  []goldenRequest{{body: goldenCodexNoOutputLimitTurn, headers: goldenCodexHeaders}},
	}}
}

func TestCodexTurnWithoutOutputLimitGetsModelOutputLimit(t *testing.T) {
	t.Parallel()
	sc := goldenDefaultOutputTokenScenarios()[0]
	h := newGoldenHarness(t, sc)
	served := h.serve(t, sc.ingress, sc.requests[0])
	require.Equal(t, http.StatusOK, served.Response.Status, "response: %+v", served.Response.Body)
	require.Len(t, served.Attempts, 1)
	body, ok := served.Attempts[0].Body.(map[string]any)
	require.True(t, ok, "outbound body %T", served.Attempts[0].Body)
	limit := body["max_completion_tokens"]
	if limit == nil {
		limit = body["max_tokens"]
	}
	require.InDelta(t, float64(goldenLongOutputLimit), limit, 1e-9)
}
