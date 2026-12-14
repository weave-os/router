package proxy

import (
	"context"
	"crypto/sha256"
	"encoding/json"

	"github.com/google/uuid"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/conversation"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
)

func linkRouteResponseSession(ctx context.Context, store sessionpin.Store, routeDecision sessionpin.RouteDecision, responseID string) error {
	links, ok := store.(sessionpin.ResponseSessionStore)
	if !ok || responseID == "" || len(routeDecision.ResponseScope) == 0 {
		return nil
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), routeDecisionWriteBudget)
	defer cancel()
	digest := sessionpin.ResponseDigest(routeDecision.ResponseScope, responseID)
	if err := links.LinkResponseSession(writeCtx, routeDecision.InstallationID, digest, routeDecision.SessionKey, routingpolicy.PinSessionTTL); err != nil {
		observability.FromContext(ctx).Warn("Failed to link Responses response to its session", "event", "route_response_session_write_failed", "err", err)
		return err
	}
	return nil
}

func withResponsesContinuation(ctx context.Context, store sessionpin.Store, apiKeyID, previousResponseID string) context.Context {
	links, ok := store.(sessionpin.ResponseSessionStore)
	installationID := requestcontext.InstallationIDFromContext(ctx)
	if !ok || previousResponseID == "" || installationID == uuid.Nil {
		return ctx
	}
	readCtx, cancel := context.WithTimeout(ctx, routeDecisionWriteBudget)
	defer cancel()
	key, found, err := links.ResponseSession(readCtx, installationID, sessionpin.ResponseDigest(responseLinkScope(ctx, apiKeyID), previousResponseID))
	if err != nil {
		observability.FromContext(ctx).Warn("Failed to read the Responses continuation session; deriving the session key from the turn", "event", "route_response_session_read_failed", "err", err)
		return ctx
	}
	if !found {
		return ctx
	}
	return sessionpin.WithResumedSessionKey(ctx, key)
}

func responseLinkScope(ctx context.Context, apiKeyID string) []byte {
	scope := struct {
		Credential       string
		ClientSession    string
		DelegatedIssuer  string
		DelegatedSession string
		GatewaySession   string
		ServingNamespace string
		Managed          bool
	}{Credential: sessionCredentialIdentity(ctx, apiKeyID), ClientSession: requestcontext.ClientIdentityFrom(ctx).SessionID}
	if session := auth.DelegatedSessionFrom(ctx); session != nil {
		scope.DelegatedIssuer, scope.DelegatedSession = session.IssuerKeyID, session.SessionID
	}
	if gateway, ok := requestcontext.UpstreamGatewayFrom(ctx); ok {
		scope.GatewaySession = gateway.SessionID
	}
	if identity, managed := requestcontext.ServingIdentityFromContext(ctx); managed {
		scope.ServingNamespace, scope.Managed = identity.StateNamespace, true
	}
	payload, _ := json.Marshal(scope)
	digest := sha256.Sum256(payload)
	return digest[:]
}

func checkHistoryTrim(ctx context.Context, tracker *conversation.CompactionTracker, sessionKey [sessionpin.SessionKeyLen]byte, installationID uuid.UUID, role string, messageCount, toolCallCount int) bool {
	if _, resumed := sessionpin.ResumedSessionKey(ctx); resumed {
		return false
	}
	return tracker.CheckAndRecord(sessionKey, installationID, role, messageCount, toolCallCount)
}
