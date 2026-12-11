package proxy

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/google/uuid"

	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"
)

type routeChatCommands struct {
	s       *Service
	surface string
}

func (c routeChatCommands) apply(
	ctx context.Context,
	env *translate.RequestEnvelope,
	headers http.Header,
	strategy router.Strategy,
	apiKeyID string,
	installationID uuid.UUID,
	routeModels []string,
) (context.Context, string, error) {
	headerValue := headers.Get(requestcontext.ForceModelHeader)
	if err := routeDecisionForceRefusal(headerValue, routeModels); err != nil {
		return ctx, "", err
	}
	if err := c.headerReachabilityRefusal(ctx, headers, headerValue); err != nil {
		return ctx, "", err
	}
	threadSessionKey := deriveSessionKeyForRequest(ctx, env, apiKeyID)
	forceModelSessionKey := deriveForceModelSessionKeyForRequest(ctx, env, apiKeyID, threadSessionKey)
	forceModel := ""
	if cmd, hasCmd := env.ExtractForceModelCommand(); hasCmd && c.s.pinStore != nil && (cmd.Clear || routeDecisionForceRefusal(cmd.Model, routeModels) == nil) {
		forcedModel, _, err := forceModelCommands{s: c.s, surface: c.surface, headers: headers}.apply(ctx, strategy, cmd, installationID, threadSessionKey, forceModelSessionKey)
		if err != nil {
			return ctx, "", err
		}
		forceModel = forcedModel
	}
	if cmd, hasCmd := env.ExtractRouterFeedbackCommand(); hasCmd {
		target := routingpolicy.SessionTarget{Strategy: strategy, InstallationID: installationID, SessionKey: threadSessionKey}
		if err := (routerFeedbackCommand{env: env, cmd: cmd, target: target}).handle(ctx, c.s); err != nil {
			return ctx, "", err
		}
	}
	ctx, headerForceModel, _, err := forceModelCommands{s: c.s, surface: c.surface, headers: headers}.applyHeader(ctx, headerValue, router.RoutingKnobsFromContext(ctx), installationID, forceModelSessionKey)
	if err != nil {
		return ctx, "", err
	}
	if headerForceModel != "" {
		forceModel = headerForceModel
	}
	return ctx, forceModel, nil
}

func (c routeChatCommands) headerReachabilityRefusal(ctx context.Context, headers http.Header, headerValue string) error {
	model, provider, known, _ := resolveForceModelWithEffort(headerValue)
	if !known {
		return nil
	}
	if _, refusal := (forceModelResolver{s: c.s, surface: c.surface, headers: headers}).reachableForcedBinding(ctx, model, provider); refusal != nil {
		return refusal
	}
	return nil
}

func routeDecisionForceRefusal(input string, routeModels []string) error {
	model, _, known, _ := resolveForceModelWithEffort(input)
	if !known || slices.Contains(routeModels, model) {
		return nil
	}
	return forcedModelExcluded(model, fmt.Sprintf("%s is not a route decision model", model))
}
