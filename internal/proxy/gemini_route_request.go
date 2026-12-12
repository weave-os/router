package proxy

import (
	"context"
	"net/http"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/subscriptions/entitlement"
	"weave-os/router/internal/translate"
)

type geminiRouteInput struct {
	env          *translate.RequestEnvelope
	feats        translate.RoutingFeatures
	forceCluster string
	promptText   string
	eligibility  credentials.Eligibility
	prefiltered  candidates.Prefiltered
}

func geminiRouteRequest(ctx context.Context, s *Service, headers http.Header, input geminiRouteInput) router.Request {
	routingPromptText, routingMessages := routingInputForRequest(ctx, input.env, input.promptText)
	return router.Request{
		RequestedModel:               input.feats.Model,
		ForceCluster:                 input.forceCluster,
		EstimatedInputTokens:         input.feats.Tokens,
		HasTools:                     input.feats.HasTools,
		HasImages:                    input.feats.HasImages,
		ImageCount:                   input.feats.ImageCount,
		TranslationRequirements:      geminiTranslationRequirements(ctx, input.env),
		ReasoningConfigurationSHA256: input.env.ReasoningConfigurationSHA256(),
		ToolConfigurationSHA256:      input.env.ToolConfigurationSHA256(),
		PromptText:                   routingPromptText,
		ConversationMessages:         routingMessages,
		AvailableTools:               availableToolsForRouting(input.env),
		Tools:                        toolsForRouting(input.env),
		ClientSessionID:              clientSessionIDForRequest(ctx, input.env),
		EnabledProviders:             input.eligibility.EnabledProviders,
		CustomBindings:               input.eligibility.CustomBindings,
		PreferredProvider:            input.eligibility.PreferredProvider,
		PlanProviders:                input.eligibility.PlanProviders,
		GatewayProviders:             s.gatewayProvidersForRequest(ctx),
		SubscriptionProviders:        s.selectableSubscriptionProviders(ctx, headers),
		Candidates:                   candidates.PrefilteredCandidates(input.prefiltered.Excluded, allowedModelsForRequest(ctx), input.prefiltered),
		PreferredModels:              preferredModelsForRequest(ctx),
		RoutingKnobs:                 router.RoutingKnobsFromContext(ctx),
		ClusterArmOverrides:          clusterArmOverridesForRequest(ctx),
		ProductEligibility:           entitlement.ModelBoundaryFromContext(ctx),
	}
}

func geminiTranslationRequirements(ctx context.Context, env *translate.RequestEnvelope) router.TranslationRequirements {
	requirements := env.TranslationRequirements(router.EndpointGeminiGenerate)
	requirements.CrossFormatEmit = geminiCrossFormatAllowed(ctx) && !requirements.NativeOnly
	return requirements
}

func withoutCodexFundingForGeminiCrossFormat(ctx context.Context) context.Context {
	if !geminiCrossFormatAllowed(ctx) {
		return ctx
	}
	return credentials.WithCodexChatEndpoint(credentials.WithSuppressedCodexSubscription(ctx))
}

func geminiCrossFormatAllowed(ctx context.Context) bool {
	return requestcontext.ClientIdentityFrom(ctx).ClientApp == requestcontext.ClientAppAntigravity
}
