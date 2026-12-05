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

func (s *Service) routeChatCommands(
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
	if cmd, hasCmd := env.ExtractForceModelCommand(); hasCmd && s.pinStore != nil {
		shown, _, err := (forceModelCommands{s}).apply(ctx, strategy, cmd, installationID, threadSessionKey, forceModelSessionKey)
		if err != nil {
			return ctx, "", err
		}
		forceModel = shown
	}
	if cmd, hasCmd := env.ExtractRouterFeedbackCommand(); hasCmd {
		target := routingpolicy.SessionTarget{Strategy: strategy, InstallationID: installationID, SessionKey: threadSessionKey}
		if err := (routerFeedbackCommand{env: env, cmd: cmd, target: target}).handle(ctx, s); err != nil {
			return ctx, "", err
		}
	}
	ctx, headerForceModel, _, err := s.applyForceModelHeaderValue(ctx, headers.Get(requestcontext.ForceModelHeader), router.RoutingKnobsFromContext(ctx), installationID, forceModelSessionKey)
	if err != nil {
		return ctx, "", err
	}
	if headerForceModel != "" {
		forceModel = headerForceModel
	}
	return ctx, forceModel, nil
}
