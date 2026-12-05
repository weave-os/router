package proxy

import (
	"context"
	"net/http"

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
) (context.Context, string, error) {
	threadSessionKey := deriveSessionKeyForRequest(ctx, env, apiKeyID)
	forceModelSessionKey := deriveForceModelSessionKeyForRequest(ctx, env, apiKeyID, threadSessionKey)
	forceModel := ""
	if cmd, hasCmd := env.ExtractForceModelCommand(); hasCmd && c.s.pinStore != nil {
		forcedModel, _, err := forceModelCommands(c).apply(ctx, strategy, cmd, installationID, threadSessionKey, forceModelSessionKey)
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
	ctx, headerForceModel, _, err := forceModelCommands(c).applyHeader(ctx, headers.Get(requestcontext.ForceModelHeader), router.RoutingKnobsFromContext(ctx), installationID, forceModelSessionKey)
	if err != nil {
		return ctx, "", err
	}
	if headerForceModel != "" {
		forceModel = headerForceModel
	}
	return ctx, forceModel, nil
}
