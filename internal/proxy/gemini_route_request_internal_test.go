package proxy

import (
	"context"
	"net/http"
	"testing"

	"weave-os/router/internal/conversation"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiRouteRequestMatchesSharedBuilder(t *testing.T) {
	t.Parallel()

	env, err := translate.ParseGemini([]byte(`{"contents":[{"role":"user","parts":[{"text":"ship the fix"}]}]}`))
	require.NoError(t, err)
	feats := env.RoutingFeatures()
	promptText, _ := conversation.TurnPromptText(feats)
	prefiltered := candidates.Prefiltered{Excluded: map[string]struct{}{"excluded-model": {}}}

	qualityBias := 0.9
	cases := []struct {
		name string
		ctx  context.Context
	}{
		{name: "no customer controls", ctx: context.Background()},
		{name: "installation preferences", ctx: context.WithValue(context.Background(), requestcontext.InstallationRoutingKnobsContextKey{}, &router.Overrides{QualityBias: &qualityBias})},
		{name: "plan-owned serving", ctx: planOwnedContext()},
		{name: "boost plan-owned serving", ctx: boostPlanOwnedContext()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svc := newEvictionTestService(&evictionStubPinStore{})
			ctx, headers := tc.ctx, http.Header{}
			eligibility, err := requestEligibility(ctx, svc, providers.ProviderGoogle, headers)
			require.NoError(t, err)
			routingPromptText, routingMessages := routingInputForRequest(ctx, env, promptText)

			shared := preRouteRequest(ctx, svc, preRouteRequestInput{
				env: env, feats: feats, endpoint: router.EndpointGeminiGenerate,
				reasoningConfigHash: env.ReasoningConfigurationSHA256(), toolConfigHash: env.ToolConfigurationSHA256(),
				promptText: routingPromptText, messages: routingMessages,
				eligibility: eligibility, gatewayProviders: svc.gatewayProvidersForRequest(ctx), header: headers, prefiltered: prefiltered,
			})
			geminiRequest := geminiRouteRequest(ctx, svc, headers, geminiRouteInput{
				env: env, feats: feats, promptText: promptText, eligibility: eligibility, prefiltered: prefiltered,
			})

			// Gemini sends no feedback key or role: the surface has no feedback
			// link, so only the shared builder fills them.
			shared.FeedbackKey = ""
			shared.FeedbackRole = ""
			// CrossFormatEmit is set on the Gemini side from geminiCrossFormatAllowed.
			shared.TranslationRequirements.CrossFormatEmit = geminiRequest.TranslationRequirements.CrossFormatEmit
			assert.Equal(t, geminiCrossFormatAllowed(ctx), geminiRequest.TranslationRequirements.CrossFormatEmit)

			assert.Equal(t, shared, geminiRequest)
		})
	}
}
