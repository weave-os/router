package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
)

type bindingCooldownClock struct{ now time.Time }

func (c *bindingCooldownClock) Now() time.Time          { return c.now }
func (c *bindingCooldownClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

// cooldownCatalogModel finds a catalog model whose first two bindings sit on
// distinct providers, so the test does not pin a model ID.
func cooldownCatalogModel(t *testing.T) (string, catalog.IndexedBinding, catalog.IndexedBinding) {
	t.Helper()
	for _, model := range catalog.Models {
		if len(model.Providers) < 2 || model.Providers[0].Provider == model.Providers[1].Provider {
			continue
		}
		bindings := catalog.EnumerateBindings(model.ID, map[string]struct{}{
			model.Providers[0].Provider: {},
			model.Providers[1].Provider: {},
		})
		if len(bindings) == 2 && bindings[0].Index == 0 && bindings[1].Index == 1 {
			return model.ID, bindings[0], bindings[1]
		}
	}
	t.Fatal("catalog has no model with two bindings on distinct providers")
	return "", catalog.IndexedBinding{}, catalog.IndexedBinding{}
}

func TestBindingCooldown_ProxyTurnsSkipStruckBinding(t *testing.T) {
	const ttl = 15 * time.Minute
	model, first, second := cooldownCatalogModel(t)
	dead := &fakeClient{name: first.Provider, outcomes: []fakeOutcome{
		{err: &providers.UpstreamErrorResponse{Status: http.StatusNotFound, Body: []byte(`{"error":{"code":"model_not_found"}}`)}},
		{err: &providers.UpstreamErrorResponse{Status: http.StatusNotFound, Body: []byte(`{"error":{"code":"model_not_found"}}`)}},
	}}
	live := &fakeClient{name: second.Provider, outcomes: []fakeOutcome{
		{writeBytes: []byte("served-1")},
		{writeBytes: []byte("served-2")},
		{writeBytes: []byte("served-3")},
	}}
	s := newServiceWithProviders(t, map[string]providers.Client{first.Provider: dead, second.Provider: live})
	s.credentials.KeyedProviders = map[string]struct{}{first.Provider: {}, second.Provider: {}}
	clock := &bindingCooldownClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	s.engine.SetRetrySleep(func(context.Context, time.Duration) error { return nil })
	s.engine.SetBindingHealth(dispatch.NewBindingHealth(ttl, clock.Now))
	decision := router.Decision{Model: model, Provider: first.Provider}

	turn := func(want string) []string {
		t.Helper()
		bindings := s.resolveBindingsForDispatch(context.Background(), decision)
		require.NotEmpty(t, bindings)
		rec := httptest.NewRecorder()
		buf := dispatch.NewPreludeBuffer(rec)
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
		_, err := fallbackFor(s).Dispatch(context.Background(), dispatch.FailoverInputs{
			Writer:          rec,
			Prelude:         buf,
			InitialDecision: decision,
			Purpose:         inference.PurposeAnthropicMessages,
			Bindings:        bindings,
			Attempt: func(ctx context.Context, d router.Decision, p dispatch.Upstream) error {
				buf.Seal()
				return p.Proxy(ctx, d, providers.PreparedRequest{}, buf, r)
			},
			FlushErr: flushBufferedIfPresent,
		})
		require.NoError(t, err)
		assert.Equal(t, want, rec.Body.String(), "exactly one served response per turn, from the live binding")
		return providersOfBindings(bindings)
	}

	assert.Equal(t, []string{first.Provider, second.Provider}, turn("served-1"))
	assert.Equal(t, 1, dead.calls)
	assert.Equal(t, 1, live.calls)

	clock.Advance(ttl - time.Second)
	assert.Equal(t, []string{second.Provider}, turn("served-2"), "the struck binding is skipped during the cooldown")
	assert.Equal(t, 1, dead.calls, "the struck binding must not be attempted again")
	assert.Equal(t, 2, live.calls)

	clock.Advance(2 * time.Second)
	assert.Equal(t, []string{first.Provider, second.Provider}, turn("served-3"), "the binding is probed again after the TTL")
	assert.Equal(t, 2, dead.calls)
	assert.Equal(t, 3, live.calls)
}

func TestBindingCooldown_ProxyBYOKModelNotFoundDoesNotStrike(t *testing.T) {
	model, first, second := cooldownCatalogModel(t)
	notFound := &providers.UpstreamErrorResponse{Status: http.StatusNotFound, Body: []byte(`{"type":"error","error":{"type":"not_found_error","message":"model: synthetic"}}`)}
	denied := &fakeClient{name: first.Provider, outcomes: []fakeOutcome{{err: notFound}, {err: notFound}}}
	live := &fakeClient{name: second.Provider, outcomes: []fakeOutcome{{writeBytes: []byte("served-1")}, {writeBytes: []byte("served-2")}}}
	s := newServiceWithProviders(t, map[string]providers.Client{first.Provider: denied, second.Provider: live})
	s.credentials.KeyedProviders = map[string]struct{}{first.Provider: {}, second.Provider: {}}
	clock := &bindingCooldownClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	health := dispatch.NewBindingHealth(15*time.Minute, clock.Now)
	s.engine.SetRetrySleep(func(context.Context, time.Duration) error { return nil })
	s.engine.SetBindingHealth(health)
	decision := router.Decision{Model: model, Provider: first.Provider}
	byok := &requestcontext.Credentials{APIKey: []byte("synthetic-byok-key"), Source: requestcontext.SourceBYOK}

	for _, want := range []string{"served-1", "served-2"} {
		rec := httptest.NewRecorder()
		buf := dispatch.NewPreludeBuffer(rec)
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
		_, err := fallbackFor(s).Dispatch(requestcontext.WithCredentials(context.Background(), byok), dispatch.FailoverInputs{
			Writer:          rec,
			Prelude:         buf,
			InitialDecision: decision,
			Purpose:         inference.PurposeAnthropicMessages,
			Bindings:        []catalog.ProviderBinding{first.ProviderBinding, second.ProviderBinding},
			Attempt: func(ctx context.Context, d router.Decision, p dispatch.Upstream) error {
				buf.Seal()
				return p.Proxy(ctx, d, providers.PreparedRequest{}, buf, r)
			},
			FlushErr: flushBufferedIfPresent,
		})
		require.NoError(t, err)
		assert.Equal(t, want, rec.Body.String())
		assert.False(t, health.Struck(first.Provider, catalog.UpstreamIDFor(model, first.UpstreamID)), "a 404 on a BYOK attempt must not strike the binding")
	}
	assert.Equal(t, 2, denied.calls)
}

func TestBindingCooldown_ProxyLegacyPrimaryOnlyIgnoresStrike(t *testing.T) {
	model, first, _ := cooldownCatalogModel(t)
	clock := &bindingCooldownClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts()}
	s.engine.SetBindingHealth(dispatch.NewBindingHealth(15*time.Minute, clock.Now))
	s.engine.BindingHealth().Strike(first.Provider, catalog.UpstreamIDFor(model, first.UpstreamID))

	bindings := s.resolveBindingsForDispatch(context.Background(), router.Decision{Model: model, Provider: first.Provider})
	assert.Equal(t, []string{first.Provider}, providersOfBindings(bindings), "nil deployment-keyed providers keeps the primary-only walk")
}

func TestBindingCooldown_ProxyStruckBindingNeverEmptiesPool(t *testing.T) {
	model, first, second := cooldownCatalogModel(t)
	clock := &bindingCooldownClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), credentials: credentials.Brokerage{
		KeyedProviders: map[string]struct{}{first.Provider: {}, second.Provider: {}},
	}}
	health := dispatch.NewBindingHealth(15*time.Minute, clock.Now)
	s.engine.SetBindingHealth(health)
	health.Strike(first.Provider, catalog.UpstreamIDFor(model, first.UpstreamID))
	health.Strike(second.Provider, catalog.UpstreamIDFor(model, second.UpstreamID))

	bindings := s.resolveBindingsForDispatch(context.Background(), router.Decision{Model: model, Provider: first.Provider})
	assert.Equal(t, []string{first.Provider, second.Provider}, providersOfBindings(bindings), "all struck keeps the catalog order")
}

func providersOfBindings(bindings []catalog.ProviderBinding) []string {
	out := make([]string, 0, len(bindings))
	for _, binding := range bindings {
		out = append(out, binding.Provider)
	}
	return out
}
