package proxy

import (
	"context"
	"strings"
	"testing"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentShadowEvaluationRoute_StripThinkingBlocksTracksSignaturesOnly(t *testing.T) {
	svc := &Service{
		strategyServing: hmmPorts(),
		engine: dispatch.NewEngine(dispatch.NewClients(map[string]providers.Client{
			providers.ProviderAnthropic: &bypassFakeProvider{},
		})),
	}
	const model = "claude-sonnet-4-6"
	eval := requestcontext.AgentShadowEvaluation{Model: model, RolloutID: "rollout-1", StateID: "state-1"}
	thinking := strings.Repeat("t", 400)

	// Thinking-only history (no Anthropic signature) on the same model must not
	// flip StripThinkingBlocks or ModelSwitched even though SignatureTokenSavings > 0.
	thinkingOnlyBody := []byte(`{"model":"` + model + `","max_tokens":1024,"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"` + thinking + `"},{"type":"text","text":"ok"}]},{"role":"user","content":"next"}]}`)
	thinkingOnlyEnv, err := translate.ParseAnthropic(thinkingOnlyBody)
	require.NoError(t, err)
	require.Greater(t, thinkingOnlyEnv.SignatureTokenSavings(), 0)

	route, err := svc.runAgentShadowEvaluationRoute(
		context.Background(),
		thinkingOnlyEnv,
		thinkingOnlyEnv.RoutingFeatures(),
		uuid.Nil,
		router.Request{RequestedModel: model},
		eval,
	)
	require.NoError(t, err)
	assert.False(t, route.StripThinkingBlocks, "same-model thinking-only history without signatures must not set StripThinkingBlocks")
	assert.False(t, route.ModelSwitched(), "same-model thinking-only history without signatures must not report ModelSwitched")

	// Signed Anthropic thinking history on the same model must still strip because
	// shadow evaluation does not read session pins to verify signature provenance.
	signedBody := []byte(`{"model":"` + model + `","max_tokens":1024,"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"` + thinking + `","signature":"` + strings.Repeat("S", 80) + `"},{"type":"text","text":"ok"}]},{"role":"user","content":"next"}]}`)
	signedEnv, err := translate.ParseAnthropic(signedBody)
	require.NoError(t, err)

	signedRoute, err := svc.runAgentShadowEvaluationRoute(
		context.Background(),
		signedEnv,
		signedEnv.RoutingFeatures(),
		uuid.Nil,
		router.Request{RequestedModel: model},
		eval,
	)
	require.NoError(t, err)
	assert.True(t, signedRoute.StripThinkingBlocks, "same-model signed Anthropic thinking history must still strip thinking blocks")
	assert.True(t, signedRoute.ModelSwitched(), "signed Anthropic thinking history must keep ModelSwitched true")
}
