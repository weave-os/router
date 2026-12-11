package proxy_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router/hmm"
)

const routeServingParityBody = `{"model":"auto","max_tokens":64,"messages":[{"role":"user","content":"design a lock-free work-stealing scheduler"}]}`

func routeServingParitySvc(fr *fakeRouter) *proxy.Service {
	clients := map[string]providers.Client{
		providers.ProviderAnthropic:            &fakeProvider{},
		providers.ProviderOpenAI:               &fakeProvider{},
		providers.ProviderConcentrateAnthropic: &fakeProvider{},
	}
	return proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(clients), nil, newFakePinStore(), false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts())
}

func TestRouteAnthropicRequest_BuildsTheSameProviderSetsAndExclusionsAsServing(t *testing.T) {
	for _, tc := range []struct {
		name string
		ctx  func(context.Context) context.Context
	}{
		{name: "weave credits allowed", ctx: func(ctx context.Context) context.Context { return ctx }},
		{name: "weave credits denied", ctx: billing.WithWeaveCreditsDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tc.ctx(authedCtxWithExternalKey(uuid.New().String(), providers.ProviderConcentrateAnthropic, []byte("synthetic-aggregator-key")))

			served := &fakeRouter{decision: hmmRouteDecision("claude-opus-5-5", 0.9)}
			request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", nil)
			_ = routeServingParitySvc(served).ProxyMessages(ctx, []byte(routeServingParityBody), httptest.NewRecorder(), request)
			require.NotNil(t, served.capturedReq)
			require.NotEmpty(t, served.capturedReq.EnabledProviders)

			routed := &fakeRouter{decision: hmmRouteDecision("claude-opus-5-5", 0.9)}
			routeCtx := flags.WithOverrides(ctx, flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact)}})
			_, err := routeServingParitySvc(routed).RouteAnthropicRequest(routeCtx, []byte(routeServingParityBody), http.Header{})
			require.NoError(t, err)
			require.NotNil(t, routed.capturedReq)

			assert.Equal(t, served.capturedReq.EnabledProviders, routed.capturedReq.EnabledProviders)
			assert.Equal(t, served.capturedReq.SubscriptionProviders, routed.capturedReq.SubscriptionProviders)
			assert.Equal(t, served.capturedReq.Candidates.ExcludedModels, routed.capturedReq.Candidates.ExcludedModels)
			assert.Equal(t, served.capturedReq.RequestedModel, routed.capturedReq.RequestedModel)
		})
	}
}
