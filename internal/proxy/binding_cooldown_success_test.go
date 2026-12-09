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
	"weave-os/router/internal/router"
)

func TestBindingCooldown_SuccessOnCooledBindingClearsEarly(t *testing.T) {
	model := "moonshotai/kimi-k2.6"
	fireworks := &fakeClient{name: providers.ProviderFireworks, outcomes: []fakeOutcome{
		{err: modelNotFound404()},
		{writeBytes: []byte("fireworks-recovered")},
		{writeBytes: []byte("fireworks-first")},
	}}
	openRouter := &fakeClient{name: providers.ProviderOpenRouter, outcomes: []fakeOutcome{
		{writeBytes: []byte("openrouter-rescue")},
		{err: &providers.UpstreamErrorResponse{Status: http.StatusBadGateway}},
	}}
	s := newServiceWithProviders(t, map[string]providers.Client{
		providers.ProviderFireworks:  fireworks,
		providers.ProviderOpenRouter: openRouter,
	})
	now := time.Date(2026, 12, 3, 16, 0, 0, 0, time.UTC)
	s.clock = func() time.Time { return now }
	s.credentials.KeyedProviders = map[string]struct{}{providers.ProviderFireworks: {}, providers.ProviderOpenRouter: {}}

	dispatchAs := func(provider string) (int, error) {
		decision := router.Decision{Model: model, Provider: provider}
		rec := httptest.NewRecorder()
		buf := dispatch.NewPreludeBuffer(rec)
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
		return fallbackFor(s).Dispatch(context.Background(), dispatch.FailoverInputs{
			Writer:          rec,
			Prelude:         buf,
			InitialDecision: decision,
			Purpose:         inference.PurposeOpenAIChatCompletions,
			Bindings:        s.resolveBindingsForDispatch(context.Background(), decision),
			Attempt: func(ctx context.Context, d router.Decision, upstream dispatch.Upstream) error {
				buf.Seal()
				return upstream.Proxy(ctx, d, providers.PreparedRequest{}, buf, r)
			},
			DeferFlushOnExhaustion: true,
		})
	}

	winner, err := dispatchAs(providers.ProviderFireworks)
	require.NoError(t, err)
	assert.Equal(t, 1, winner)
	assert.True(t, s.engine.CooledProviders(model, now)[providers.ProviderFireworks])

	winner, err = dispatchAs(providers.ProviderOpenRouter)
	require.NoError(t, err)
	assert.Equal(t, 1, winner, "OpenRouter fails, then the cooled Fireworks binding succeeds")
	assert.Empty(t, s.engine.CooledProviders(model, now), "success clears the cooldown before expiry")

	winner, err = dispatchAs(providers.ProviderFireworks)
	require.NoError(t, err)
	assert.Equal(t, 0, winner, "Fireworks returns to first position immediately")
	assert.Equal(t, 3, fireworks.calls)
	assert.Equal(t, 2, openRouter.calls)
}
