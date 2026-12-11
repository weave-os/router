package proxy

import (
	"context"
	"net/http"
	"strings"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/subscriptions"
	"weave-os/router/internal/translate"
)

func codexLossyRescueNeeded(ctx context.Context, s *Service, headers http.Header, nativeBody []byte) func(conversion translate.ResponsesConversion) bool {
	return func(conversion translate.ResponsesConversion) bool {
		constraints, valid := translationConstraints(conversion.Requirements)
		if provider, forced := forcedProviderForResponsesTurn(ctx, s, headers, nativeBody, conversion.Body); forced && (!valid || !supportsAllConstraints(provider, constraints)) {
			observability.FromContext(ctx).Info("Forced model is outside the Responses wire family; converting native-only history lossily",
				"forced_provider", provider)
			return true
		}
		model := conversion.Model
		return s.codexSubscriptionExhausted(ctx, headers) && !s.credentials.LinkedSeatCanCover(ctx, providers.ProviderOpenAI, model) &&
			(requestcontext.CodexSubscriptionCanAttemptModel(model) || !codexPoolHasFreeSeat(ctx, s))
	}
}

func forcedProviderForResponsesTurn(ctx context.Context, s *Service, headers http.Header, nativeBody, chatBody []byte) (string, bool) {
	if raw := strings.TrimSpace(headers.Get(requestcontext.ForceModelHeader)); raw != "" {
		_, provider, known := resolveForceModel(raw)
		return provider, known
	}
	env, err := translate.ParseOpenAI(chatBody)
	if err != nil {
		return "", false
	}
	turnCtx := context.WithValue(ctx, nativeResponsesBodyContextKey{}, nativeBody)
	apiKeyID := requestcontext.APIKeyIDFromContext(ctx)
	threadKey := deriveSessionKeyForRequest(turnCtx, env, apiKeyID)
	isSubagent := turntype.IsSubAgent(env, subAgentHintForRequest(turnCtx, headers.Get("x-weave-subagent-type")), openCodeCaller(requestcontext.ClientIdentityFrom(ctx)))
	pin, found, _ := routingpolicy.NewForceModelPins(s.pinStore, s.clock.Now).Load(ctx, deriveForceModelSessionKeyForRequest(turnCtx, env, apiKeyID, threadKey), sessionKeyHex(threadKey), isSubagent)
	return pin.Provider, found && auth.DelegatedModelAllowed(ctx, pin.Model)
}

func checkDelegatedForceHeader(ctx context.Context, headers http.Header) error {
	if auth.DelegatedModelScopeFrom(ctx) == nil {
		return nil
	}
	model, _, known := resolveForceModel(strings.TrimSpace(headers.Get(requestcontext.ForceModelHeader)))
	if known && !auth.DelegatedModelAllowed(ctx, model) {
		return dispatch.ErrDelegatedModelNotAllowed
	}
	return nil
}

func scopedResponsesClassifierInput(ctx context.Context, s *Service, body []byte, headers http.Header) (context.Context, error) {
	if err := checkDelegatedForceHeader(ctx, headers); err != nil {
		return ctx, err
	}
	ctx, _, err := withTurnClassifierInput(ctx, s, body, router.EndpointOpenAIResponses)
	return ctx, err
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
