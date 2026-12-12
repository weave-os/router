package dispatch_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
)

func TestUpstreamProxySendsThroughWrappedClient(t *testing.T) {
	sentinel := assert.AnError
	client := &fakeUpstream{errs: []error{sentinel}}
	err := dispatch.NewUpstream(client).Proxy(context.Background(), router.Decision{Provider: providers.ProviderFireworks, Model: "kimi-k2.5"},
		providers.PreparedRequest{}, httptest.NewRecorder(), httptest.NewRequestWithContext(context.Background(), "POST", "/v1/messages", nil))

	require.ErrorIs(t, err, sentinel)
	assert.Equal(t, []string{"kimi-k2.5"}, client.models)
}

func TestUpstreamEnforcesDelegatedModelScope(t *testing.T) {
	const allowed = "claude-opus-4-8"
	ctx := auth.WithDelegatedSession(t.Context(), &auth.DelegatedSession{AllowedModels: map[string]struct{}{allowed: {}}})
	client := &scopedUpstreamRecorder{}
	upstream := dispatch.NewUpstream(client)
	decision := router.Decision{Provider: providers.ProviderAnthropic, Model: allowed}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", nil)

	prep := providers.PreparedRequest{
		Body:    []byte(`{"model":"claude-opus-4-8","fallbacks":"default","stream":true}`),
		Headers: http.Header{"Anthropic-Beta": {"context-1m-2025-08-07", "server-side-fallback-2026-07-01"}},
	}
	rec := httptest.NewRecorder()
	require.NoError(t, upstream.Proxy(ctx, decision, prep, rec, req))
	require.Len(t, client.prepared, 1)
	assert.JSONEq(t, `{"model":"claude-opus-4-8","stream":true}`, string(client.prepared[0].Body))
	assert.Equal(t, []string{"context-1m-2025-08-07"}, client.prepared[0].Headers.Values("Anthropic-Beta"))
	assert.Len(t, prep.Headers.Values("Anthropic-Beta"), 2)

	mismatch := providers.PreparedRequest{Body: []byte(`{"model":"gpt-5-mini"}`)}
	require.ErrorIs(t, upstream.Proxy(ctx, decision, mismatch, rec, req), dispatch.ErrTargetMismatch)
	decision.Model = "gpt-5-mini"
	require.ErrorIs(t, upstream.Proxy(ctx, decision, mismatch, rec, req), dispatch.ErrDelegatedModelNotAllowed)
	require.ErrorIs(t, upstream.Passthrough(ctx, prep, rec, req), dispatch.ErrDelegatedModelNotAllowed)
	assert.Len(t, client.prepared, 1, "denied attempts must never reach the client")
	assert.Empty(t, client.bodies, "passthrough without a verified model must never reach the client")
}

func TestScopedUpstreamAcceptsPlannedWireModel(t *testing.T) {
	const model = "gpt-5-mini"
	ctx := auth.WithDelegatedSession(t.Context(), &auth.DelegatedSession{AllowedModels: map[string]struct{}{model: {}}})
	client := &scopedUpstreamRecorder{}
	target := inference.Target{CatalogID: model, Provider: providers.ProviderOpenRouter, UpstreamID: "configured-model-alias"}
	upstream := dispatch.NewUpstream(dispatch.GuardTarget(client, target))
	decision := router.Decision{Model: model, Provider: target.Provider}
	prep := providers.PreparedRequest{Endpoint: providers.EndpointResponses, Body: []byte(`{"model":"configured-model-alias","models":["gpt-6-sol"],"route":"fallback","input":"synthetic"}`)}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", nil)
	require.NoError(t, upstream.Proxy(ctx, decision, prep, httptest.NewRecorder(), req))
	require.Len(t, client.prepared, 1)
	assert.JSONEq(t, `{"model":"configured-model-alias","input":"synthetic"}`, string(client.prepared[0].Body))
}

func TestScopedUpstreamAcceptsDirectBindingWireModel(t *testing.T) {
	const model = "moonshotai/kimi-k2.6"
	const provider = providers.ProviderFireworks
	binding, ok := catalog.BindingFor(model, provider)
	require.True(t, ok)
	require.NotEmpty(t, binding.UpstreamID)
	require.NotEqual(t, model, binding.UpstreamID)
	ctx := auth.WithDelegatedSession(t.Context(), &auth.DelegatedSession{AllowedModels: map[string]struct{}{model: {}}})
	client := &scopedUpstreamRecorder{}
	prep := providers.PreparedRequest{Body: []byte(`{"model":"` + binding.UpstreamID + `","input":"synthetic"}`)}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", nil)
	require.NoError(t, dispatch.NewUpstream(client).Proxy(ctx, router.Decision{Model: model, Provider: provider}, prep, httptest.NewRecorder(), req))
	require.Len(t, client.prepared, 1)
	assert.JSONEq(t, string(prep.Body), string(client.prepared[0].Body))
}

type scopedUpstreamRecorder struct {
	passthroughRecorder
	prepared []providers.PreparedRequest
}

func (c *scopedUpstreamRecorder) Proxy(_ context.Context, _ router.Decision, prep providers.PreparedRequest, _ http.ResponseWriter, _ *http.Request) error {
	c.prepared = append(c.prepared, prep)
	return nil
}

func TestUpstreamKeepsTargetGuard(t *testing.T) {
	client := &fakeUpstream{}
	err := dispatch.NewUpstream(dispatch.GuardTarget(client, primary)).Proxy(context.Background(), router.Decision{Provider: providers.ProviderOpenRouter, Model: "kimi-k2.5"},
		providers.PreparedRequest{}, httptest.NewRecorder(), httptest.NewRequestWithContext(context.Background(), "POST", "/v1/messages", nil))

	require.ErrorIs(t, err, dispatch.ErrTargetMismatch)
	assert.Empty(t, client.models)
}

type passthroughRecorder struct {
	fakeUpstream
	bodies []string
}

func (p *passthroughRecorder) Passthrough(_ context.Context, prep providers.PreparedRequest, _ http.ResponseWriter, _ *http.Request) error {
	p.bodies = append(p.bodies, string(prep.Body))
	return nil
}

func TestClientsUpstreamPassesThroughNamedClient(t *testing.T) {
	client := &passthroughRecorder{}
	upstream, err := dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: client}).Upstream(providers.ProviderAnthropic)
	require.NoError(t, err)

	require.NoError(t, upstream.Passthrough(context.Background(), providers.PreparedRequest{Body: []byte(`{"model":"m"}`)},
		httptest.NewRecorder(), httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1/messages/count_tokens", nil)))
	assert.Equal(t, []string{`{"model":"m"}`}, client.bodies)
}

func TestClientsUpstreamRejectsUnconfiguredProvider(t *testing.T) {
	_, err := dispatch.NewClients(nil).Upstream(providers.ProviderAnthropic)
	require.ErrorIs(t, err, dispatch.ErrProviderNotConfigured)
}

func TestUpstream_SkipsCanceledCalls(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	client := &passthroughRecorder{}
	observed := false
	upstream := dispatch.NewUpstream(dispatch.ObservePrepared(client, func(context.Context, []byte) { observed = true }))
	prep := providers.PreparedRequest{Body: []byte(`{"model":"kimi-k2.5"}`)}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", nil)
	decision := router.Decision{Model: primary.CatalogID, Provider: primary.Provider}

	t.Run("proxy", func(t *testing.T) {
		err := upstream.Proxy(ctx, decision, prep, httptest.NewRecorder(), req)
		assert.Empty(t, client.models, "provider must not run after streaming preparation cancels")
		require.ErrorIs(t, err, context.Canceled)
	})
	t.Run("passthrough", func(t *testing.T) {
		err := upstream.Passthrough(ctx, prep, httptest.NewRecorder(), req)
		assert.Empty(t, client.bodies, "provider must not run for a canceled passthrough")
		require.ErrorIs(t, err, context.Canceled)
	})
	assert.False(t, observed, "canceled work must not reach the prepared-request observer")
}
