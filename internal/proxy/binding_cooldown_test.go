package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

const bindingCooldownTestModel = "moonshotai/kimi-k2.6"

func modelNotFound404() error {
	return &providers.UpstreamErrorResponse{
		Status: http.StatusNotFound,
		Body:   []byte(`{"error":{"code":"model_not_found","message":"Model not found, inaccessible, and/or not deployed"}}`),
	}
}

type bindingCooldownTurn struct {
	s     *Service
	ctx   func() context.Context
	model string
}

func (turn bindingCooldownTurn) dispatch(t *testing.T) (int, error) {
	t.Helper()
	ctx := turn.ctx()
	decision := router.Decision{Model: turn.model, Provider: providers.ProviderFireworks}
	rec := httptest.NewRecorder()
	buf := dispatch.NewPreludeBuffer(rec)
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
	return fallbackFor(turn.s).Dispatch(ctx, dispatch.FailoverInputs{
		Writer:          rec,
		Prelude:         buf,
		InitialDecision: decision,
		Purpose:         inference.PurposeOpenAIChatCompletions,
		Bindings:        turn.s.resolveBindingsForDispatch(ctx, decision),
		Attempt: func(ctx context.Context, d router.Decision, p dispatch.Upstream) error {
			buf.Seal()
			return p.Proxy(ctx, d, providers.PreparedRequest{}, buf, r)
		},
		DeferFlushOnExhaustion: true,
	})
}

func TestBindingCooldown_DeploymentKeyedModelNotFoundSkipsBindingUntilExpiry(t *testing.T) {
	model := bindingCooldownTestModel
	fireworks := &fakeClient{name: providers.ProviderFireworks, outcomes: []fakeOutcome{
		{err: modelNotFound404()},
		{writeBytes: []byte("fireworks-back")},
	}}
	openRouter := &fakeClient{name: providers.ProviderOpenRouter, outcomes: []fakeOutcome{
		{writeBytes: []byte("openrouter-1")},
		{writeBytes: []byte("openrouter-2")},
	}}
	s := newServiceWithProviders(t, map[string]providers.Client{
		providers.ProviderFireworks:  fireworks,
		providers.ProviderOpenRouter: openRouter,
	})
	now := time.Date(2026, 12, 3, 16, 0, 0, 0, time.UTC)
	s.clock = func() time.Time { return now }
	s.credentials.KeyedProviders = map[string]struct{}{providers.ProviderFireworks: {}, providers.ProviderOpenRouter: {}}
	turn := bindingCooldownTurn{s: s, ctx: context.Background, model: model}

	winner, err := turn.dispatch(t)
	require.NoError(t, err)
	assert.Equal(t, 1, winner, "turn 1 fails over from the dead Fireworks binding")
	assert.Equal(t, 1, fireworks.calls)
	assert.Equal(t, 1, openRouter.calls)

	now = now.Add(time.Minute)
	winner, err = turn.dispatch(t)
	require.NoError(t, err)
	assert.Equal(t, 0, winner, "inside the cooldown OpenRouter is the first attempt")
	assert.Equal(t, 1, fireworks.calls, "the struck Fireworks binding is not called inside the cooldown")
	assert.Equal(t, 2, openRouter.calls)

	now = now.Add(5 * time.Minute)
	bindings := s.resolveBindingsForDispatch(context.Background(), router.Decision{Model: model, Provider: providers.ProviderFireworks})
	require.NotEmpty(t, bindings)
	assert.Equal(t, providers.ProviderFireworks, bindings[0].Provider, "after expiry Fireworks is first again")
	winner, err = turn.dispatch(t)
	require.NoError(t, err)
	assert.Equal(t, 0, winner)
	assert.Equal(t, 2, fireworks.calls, "after expiry Fireworks is attempted first again")
	assert.Equal(t, 2, openRouter.calls)
}

func TestBindingCooldown_OnlyDeploymentKeyedAttemptsStrike(t *testing.T) {
	model := bindingCooldownTestModel
	withCreds := func(creds *requestcontext.Credentials) func() context.Context {
		return func() context.Context {
			return context.WithValue(context.Background(), requestcontext.CredentialsContextKey{}, creds)
		}
	}
	cases := []struct {
		name   string
		ctx    func() context.Context
		strike bool
	}{
		{name: "byok key", ctx: withCreds(&requestcontext.Credentials{APIKey: []byte("fw-byok-synthetic"), Source: requestcontext.SourceBYOK})},
		{name: "client key", ctx: withCreds(&requestcontext.Credentials{APIKey: []byte("fw-client-synthetic"), Source: requestcontext.SourceClient})},
		{name: "gateway base url override", ctx: withCreds(&requestcontext.Credentials{APIKey: []byte("gw-synthetic"), Source: requestcontext.SourceBYOK, BaseURL: "https://gateway.example.test"})},
		{name: "subscription oauth", ctx: withCreds(&requestcontext.Credentials{APIKey: []byte("oauth-synthetic"), Source: requestcontext.SourceSubscription, OAuth: true})},
		{name: "deployment key", ctx: context.Background, strike: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fireworks := &fakeClient{name: providers.ProviderFireworks, outcomes: []fakeOutcome{
				{err: modelNotFound404()},
				{writeBytes: []byte("fireworks-2")},
			}}
			openRouter := &fakeClient{name: providers.ProviderOpenRouter, outcomes: []fakeOutcome{
				{writeBytes: []byte("openrouter-1")},
				{writeBytes: []byte("openrouter-2")},
			}}
			s := newServiceWithProviders(t, map[string]providers.Client{
				providers.ProviderFireworks:  fireworks,
				providers.ProviderOpenRouter: openRouter,
			})
			now := time.Date(2026, 12, 3, 16, 0, 0, 0, time.UTC)
			s.clock = func() time.Time { return now }
			s.credentials.KeyedProviders = map[string]struct{}{providers.ProviderFireworks: {}, providers.ProviderOpenRouter: {}}
			turn := bindingCooldownTurn{s: s, ctx: tc.ctx, model: model}

			_, _ = turn.dispatch(t)
			require.Equal(t, 1, fireworks.calls)
			now = now.Add(time.Minute)
			turn.ctx = context.Background
			_, err := turn.dispatch(t)
			require.NoError(t, err)

			if tc.strike {
				assert.Equal(t, 1, fireworks.calls, "a deployment-keyed model_not_found cools the shared binding")
				return
			}
			assert.Equal(t, 2, fireworks.calls, "a 404 on caller-owned credentials must not cool the shared binding")
		})
	}
}
