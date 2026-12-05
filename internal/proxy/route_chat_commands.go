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
	s *Service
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
	threadSessionKey := deriveSessionKeyForRequest(ctx, env, apiKeyID)
	forceModelSessionKey := deriveForceModelSessionKeyForRequest(ctx, env, apiKeyID, threadSessionKey)
	forceModel := ""
	if cmd, hasCmd := env.ExtractForceModelCommand(); hasCmd && c.s.pinStore != nil {
		if err := routeDecisionForceRefusal(cmd.Model, routeModels); !cmd.Clear && err != nil {
			return ctx, "", err
		}
		forcedModel, ack, err := forceModelCommands(c).apply(ctx, strategy, cmd, installationID, threadSessionKey, forceModelSessionKey)
		if err != nil {
			return ctx, "", err
		}
		if err := ack.force.refusal(cmd.Model); err != nil {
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
	ctx, headerForceModel, _, err := forceModelCommands(c).applyHeader(ctx, headerValue, router.RoutingKnobsFromContext(ctx), installationID, forceModelSessionKey)
	if err != nil {
		return ctx, "", err
	}
	if headerForceModel != "" {
		forceModel = headerForceModel
	}
	return ctx, forceModel, nil
}

func routeDecisionForceRefusal(input string, routeModels []string) error {
	model, _, known, _ := resolveForceModelWithEffort(input)
	if !known || slices.Contains(routeModels, model) {
		return nil
	}
	return forcedModelExcluded(model, fmt.Sprintf("%s is not a route decision model", model))
}

func (a forceAcknowledgment) refusal(input string) error {
	switch a.rejection {
	case forceUnknownModel:
		return &ForcedModelUnknownError{Model: input}
	case forceExcludedModel:
		return forcedModelExcluded(input, a.reason)
	default:
		return nil
	}
}
