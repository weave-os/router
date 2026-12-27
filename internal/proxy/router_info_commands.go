package proxy

import (
	"context"
	"net/http"

	"weave-os/router/internal/conversation"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/translate"
)

type routerInfoCommands struct {
	s       *Service
	surface string
	headers http.Header
}

func (c routerInfoCommands) session(
	ctx context.Context,
	w http.ResponseWriter,
	env *translate.RequestEnvelope,
	inputTokens int,
) error {
	identity := requestcontext.ClientIdentityFrom(ctx)
	ack := newCommandAcknowledgment(translate.CommandRouterSession)
	ack.sessionID, ack.clientApp = identity.SessionID, identity.ClientApp

	observability.FromContext(ctx).Debug("/router-session: answered from request identity",
		"has_session_id", identity.SessionID != "",
		"client_app", identity.ClientApp,
	)

	return writeCommandAcknowledgment(ctx, w, env, ack, inputTokens)
}

func (c routerInfoCommands) help(
	ctx context.Context,
	w http.ResponseWriter,
	env *translate.RequestEnvelope,
	inputTokens int,
) error {
	ack := newCommandAcknowledgment(translate.CommandRouterHelp)
	ack.clientApp = requestcontext.ClientIdentityFrom(ctx).ClientApp
	return writeCommandAcknowledgment(ctx, w, env, ack, inputTokens)
}

func (c routerInfoCommands) listModels(
	ctx context.Context,
	w http.ResponseWriter,
	env *translate.RequestEnvelope,
	inputTokens int,
) error {
	models := conversation.ListForceableModels(ctx, forceModelNames(), newListModelsResolver(ctx, forceModelResolver(c)))
	ack := newCommandAcknowledgment(translate.CommandListModels)
	ack.forceable = models
	ack.clientApp = requestcontext.ClientIdentityFrom(ctx).ClientApp
	return writeCommandAcknowledgment(ctx, w, env, ack, inputTokens)
}
