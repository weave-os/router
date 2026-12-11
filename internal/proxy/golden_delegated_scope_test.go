package proxy_test

import (
	"context"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

// scopedTokenContext decorates a request the way the delegated-session-scope
// middleware leaves it: the verified session plus the intersected subset.
func scopedTokenContext(models ...string) func(context.Context) context.Context {
	return func(ctx context.Context) context.Context {
		ctx = auth.WithDelegatedSession(ctx, &auth.DelegatedSession{
			IssuerKeyID: "issuer-1", SessionID: "session-1", AllowedModels: models,
		})
		return context.WithValue(ctx, requestcontext.RequestAllowedModelsContextKey{},
			proxy.RequestAllowedModels{Requested: models, Effective: models, Caller: models})
	}
}

// goldenDelegatedScopeScenarios pin issue #3166's acceptance behavior with a
// candidate-blind router whose fallback order is Mid (A), High (C), Low (B):
// a token scoped to {A, B} must never let C receive an upstream call.
func goldenDelegatedScopeScenarios() []goldenScenario {
	hmm := router.StrategyHMMEmbedding
	overloaded := goldenUpstreamError(503, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`)
	upstreams := func() map[string][]goldenStep {
		return map[string][]goldenStep{
			providers.ProviderAnthropic: {overloaded, overloaded, overloaded, overloaded, overloaded, anthropicOK(false, "ok")},
		}
	}
	scopedAB := scopedTokenContext(routingPolicyMid, routingPolicyLow)
	return []goldenScenario{
		{name: "delegated_scope_fallback_skips_unscoped_model", ingress: ingressAnthropic, upstreams: upstreams(),
			configure: candidateBlindSetup(hmm, nil, nil, candidateBlindPick(hmm, providers.ProviderAnthropic, routingPolicyMid, routingPolicyHigh, routingPolicyLow)),
			requests:  []goldenRequest{{body: routingPolicyFirstTurn, decorateContext: scopedAB}}},
		{name: "delegated_scope_no_eligible_fallback_fails", ingress: ingressAnthropic, upstreams: upstreams(),
			configure: candidateBlindSetup(hmm, nil, nil, candidateBlindPick(hmm, providers.ProviderAnthropic, routingPolicyMid, routingPolicyHigh)),
			requests:  []goldenRequest{{body: routingPolicyFirstTurn, decorateContext: scopedAB}}},
		{name: "delegated_scope_unscoped_keeps_existing_fallback", ingress: ingressAnthropic, upstreams: upstreams(),
			configure: candidateBlindSetup(hmm, nil, nil, candidateBlindPick(hmm, providers.ProviderAnthropic, routingPolicyMid, routingPolicyHigh, routingPolicyLow)),
			requests:  []goldenRequest{{body: routingPolicyFirstTurn}}},
	}
}
