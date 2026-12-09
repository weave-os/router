package proxy

import (
	"context"

	"github.com/google/uuid"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
)

func linkRouteResponseSession(ctx context.Context, store sessionpin.Store, routeDecision sessionpin.RouteDecision, responseID string) {
	links, ok := store.(sessionpin.ResponseSessionStore)
	if !ok || responseID == "" {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), routeDecisionWriteBudget)
	defer cancel()
	digest := sessionpin.ResponseDigest(sessionCredentialIdentity(ctx, requestcontext.APIKeyIDFromContext(ctx)), responseID)
	if err := links.LinkResponseSession(writeCtx, routeDecision.InstallationID, digest, routeDecision.SessionKey, routingpolicy.PinSessionTTL); err != nil {
		observability.FromContext(ctx).Warn("Failed to link Responses response to its session", "event", "route_response_session_write_failed", "err", err)
	}
}

func withResponsesContinuation(ctx context.Context, store sessionpin.Store, apiKeyID, previousResponseID string) context.Context {
	links, ok := store.(sessionpin.ResponseSessionStore)
	installationID := requestcontext.InstallationIDFromContext(ctx)
	if !ok || previousResponseID == "" || installationID == uuid.Nil {
		return ctx
	}
	readCtx, cancel := context.WithTimeout(ctx, routeDecisionWriteBudget)
	defer cancel()
	key, found, err := links.ResponseSession(readCtx, installationID, sessionpin.ResponseDigest(sessionCredentialIdentity(ctx, apiKeyID), previousResponseID))
	if err != nil {
		observability.FromContext(ctx).Warn("Failed to read the Responses continuation session; deriving the session key from the turn", "event", "route_response_session_read_failed", "err", err)
		return ctx
	}
	if !found {
		return ctx
	}
	return sessionpin.WithResumedSessionKey(ctx, key)
}
