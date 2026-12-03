package proxy

import (
	"context"
	"slices"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/subscriptions/entitlement"
	"weave-os/router/internal/translate"
)

func refuseExplicitModelOutsideProduct(ctx context.Context, model string) error {
	model, _ = translate.CanonicalModel(model)
	if model == "" || router.IsRoutingModel(model) || installRouterPlaceholder(model) {
		return nil
	}
	return credentials.ProductEligibilityRefusal(ctx, entitlement.ModelBoundaryFromContext(ctx), model)
}

func refuseRequestedModelOutsideProduct(ctx context.Context, model string, endpoint router.TranslationEndpoint) error {
	app := requestcontext.ClientIdentityFrom(ctx).ClientApp
	if endpoint == router.EndpointAnthropicMessages && app == requestcontext.ClientAppClaudeCode {
		return nil
	}
	if endpoint == router.EndpointOpenAIResponses && app == requestcontext.ClientAppCodex {
		return nil
	}
	return refuseExplicitModelOutsideProduct(ctx, model)
}

func refuseClaudeCodePickOutsideProduct(ctx context.Context, model string, turn turntype.TurnType) error {
	if requestcontext.ClientIdentityFrom(ctx).ClientApp != requestcontext.ClientAppClaudeCode {
		return nil
	}
	if !auth.ClientModelPassthroughFrom(ctx) || clientDefaultModelTurn(turn) {
		return nil
	}
	return refuseExplicitModelOutsideProduct(ctx, model)
}

func clientDefaultModelTurn(turn turntype.TurnType) bool {
	return slices.Contains([]turntype.TurnType{
		turntype.Probe, turntype.TitleGen, turntype.Recap, turntype.Classifier, turntype.SubAgentDispatch,
	}, turn)
}

func turnPassthroughDecision(ctx context.Context, s *Service, req router.Request, turn turntype.TurnType) (context.Context, router.Decision, bool, error) {
	if err := refuseClaudeCodePickOutsideProduct(ctx, req.RequestedModel, turn); err != nil {
		return ctx, router.Decision{}, true, err
	}
	return s.passthroughDecision(ctx, req)
}

func installRouterPlaceholder(model string) bool {
	return model == automaticProbeModel || model == installRouterModelID
}
