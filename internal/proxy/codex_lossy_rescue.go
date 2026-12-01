package proxy

import (
	"context"
	"net/http"
	"strings"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/subscriptions"
	"weave-os/router/internal/translate"
)

func codexLossyRescueNeeded(ctx context.Context, s *Service, headers http.Header, nativeBody []byte) func(model string) bool {
	return func(model string) bool {
		if provider, forced := forcedProviderOutsideResponsesFamily(ctx, s, headers, nativeBody); forced {
			observability.FromContext(ctx).Info("Forced model is outside the Responses wire family; converting native-only history lossily",
				"forced_provider", provider)
			return true
		}
		return s.codexSubscriptionExhausted(ctx, headers) && !s.credentials.LinkedSeatCanCover(ctx, providers.ProviderOpenAI, model) &&
			(requestcontext.CodexSubscriptionCanAttemptModel(model) || !codexPoolHasFreeSeat(ctx, s))
	}
}

func forcedProviderOutsideResponsesFamily(ctx context.Context, s *Service, headers http.Header, nativeBody []byte) (string, bool) {
	provider, forced := forcedProviderForResponsesTurn(ctx, s, headers, nativeBody)
	return provider, forced && provider != providers.ProviderOpenAI
}

func forcedProviderForResponsesTurn(ctx context.Context, s *Service, headers http.Header, nativeBody []byte) (string, bool) {
	if raw := strings.TrimSpace(headers.Get(requestcontext.ForceModelHeader)); raw != "" {
		_, provider, known := resolveForceModel(raw)
		return provider, known
	}
	clientSessionID := requestcontext.ClientIdentityFrom(ctx).SessionID
	if clientSessionID == "" {
		return "", false
	}
	credentialIdentity := sessionCredentialIdentity(ctx, requestcontext.APIKeyIDFromContext(ctx))
	key := requestcontext.ConversationKey(credentialIdentity, clientSessionID, forceModelSessionKeyDomain, [sessionpin.SessionKeyLen]byte{})
	return routingpolicy.NewForceModelPins(s.pinStore, s.clock.Now).ForcedProvider(ctx, key, translate.CodexSubagentPath(nativeBody) != "")
}

func codexPoolHasFreeSeat(ctx context.Context, s *Service) bool {
	if s.credentials.ManagedSubscriptions == nil || credentials.ManagedSubscriptionEnrollmentUnavailable(ctx) {
		return false
	}
	now := s.clock.Now()
	return credentials.ManagedSeatCanCover(ctx, subscriptions.ProviderCodex, now, func(candidate credentials.ManagedSubscriptionCandidate) bool {
		return s.credentials.ManagedAccountQuotaExhausted(ctx, candidate, now)
	})
}
