package proxy

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
)

func TestBindingCooldownSuccessClearsEarly(t *testing.T) {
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
	turn := bindingCooldownTurn{s: s, ctx: context.Background, model: bindingCooldownTestModel}

	winner, err := turn.dispatch(t)
	require.NoError(t, err)
	assert.Equal(t, 1, winner)
	require.True(t, s.engine.CooledProviders(turn.model, now)[providers.ProviderFireworks])

	winner, err = turn.dispatch(t)
	require.NoError(t, err)
	assert.Equal(t, 1, winner, "the healthy sibling fails, then the cooled binding succeeds")
	assert.Empty(t, s.engine.CooledProviders(turn.model, now), "success clears the cooldown before expiry")

	winner, err = turn.dispatch(t)
	require.NoError(t, err)
	assert.Equal(t, 0, winner, "the recovered binding returns to first position immediately")
	assert.Equal(t, 3, fireworks.calls)
	assert.Equal(t, 2, openRouter.calls)
}
