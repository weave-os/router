package dispatch_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
)

// Synthetic two-binding model: binding A goes dead with a 404 model_not_found,
// binding B keeps serving. No real catalog or upstream IDs.
const (
	cooldownModel     = "synthetic/cooldown-model"
	cooldownProviderA = "synthetic-provider-a"
	cooldownProviderB = "synthetic-provider-b"
	cooldownUpstreamA = "synthetic/upstream-a"
	cooldownUpstreamB = "synthetic/upstream-b"
	cooldownTTL       = 15 * time.Minute
)

var (
	cooldownBindingA = catalog.ProviderBinding{Provider: cooldownProviderA, UpstreamID: cooldownUpstreamA}
	cooldownBindingB = catalog.ProviderBinding{Provider: cooldownProviderB, UpstreamID: cooldownUpstreamB}
)

type cooldownClock struct{ now time.Time }

func (c *cooldownClock) Now() time.Time          { return c.now }
func (c *cooldownClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

// scriptedBinding answers every call with err; a nil err serves the turn.
type scriptedBinding struct {
	err   error
	calls int
}

func (s *scriptedBinding) Proxy(context.Context, router.Decision, providers.PreparedRequest, http.ResponseWriter, *http.Request) error {
	s.calls++
	return s.err
}

func (s *scriptedBinding) Passthrough(context.Context, providers.PreparedRequest, http.ResponseWriter, *http.Request) error {
	return nil
}

// bodylessNotFound is a buffered 404 without model evidence.
func bodylessNotFound() error {
	return &providers.UpstreamErrorResponse{Status: http.StatusNotFound}
}

// deadModelNotFound is the buffered 404 a dead binding answers with.
func deadModelNotFound() error {
	return &providers.UpstreamErrorResponse{
		Status: http.StatusNotFound,
		Body:   []byte(`{"error":{"code":"model_not_found","message":"model not found"}}`),
	}
}

type cooldownHarness struct {
	clock    *cooldownClock
	engine   *dispatch.Engine
	health   *dispatch.BindingHealth
	a, b     *scriptedBinding
	bindings []catalog.ProviderBinding

	// attemptCreds, when set, reports the credential a leased account used.
	attemptCreds func(context.Context) *requestcontext.Credentials
}

func newCooldownHarness(t *testing.T, aErr error, bindings ...catalog.ProviderBinding) *cooldownHarness {
	t.Helper()
	if len(bindings) == 0 {
		bindings = []catalog.ProviderBinding{cooldownBindingA, cooldownBindingB}
	}
	h := &cooldownHarness{
		clock:    &cooldownClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
		a:        &scriptedBinding{err: aErr},
		b:        &scriptedBinding{},
		bindings: bindings,
	}
	h.engine = dispatch.NewEngine(dispatch.NewClients(map[string]providers.Client{
		cooldownProviderA: h.a,
		cooldownProviderB: h.b,
	}))
	h.engine.SetRetrySleep(func(context.Context, time.Duration) error { return nil })
	h.health = dispatch.NewBindingHealth(cooldownTTL, h.clock.Now)
	h.engine.SetBindingHealth(h.health)
	return h
}

type cooldownTurn struct {
	attempted []string
	served    []string
	result    dispatch.Result
	err       error
}

// turn orders the bindings through the Engine's BindingHealth and dispatches
// one deployment-keyed turn. prepare, when set, injects the attempt's own
// credentials the way the proxy transport does.
func (h *cooldownHarness) turn(t *testing.T, prepare func(context.Context, dispatch.Attempt) (context.Context, error)) cooldownTurn {
	t.Helper()
	usable := h.engine.BindingHealth().UsableForTest(cooldownModel, h.bindings)
	require.NotEmpty(t, usable, "a binding pool must never be emptied by the cooldown")
	targets := make([]inference.Target, 0, len(usable))
	for _, binding := range usable {
		index := -1
		for i, candidate := range h.bindings {
			if candidate == binding {
				index = i
				break
			}
		}
		require.GreaterOrEqual(t, index, 0)
		targets = append(targets, inference.Target{
			CatalogID:    cooldownModel,
			Provider:     binding.Provider,
			UpstreamID:   catalog.UpstreamIDFor(cooldownModel, binding.UpstreamID),
			BindingIndex: index,
		})
	}
	exec, err := h.engine.ResolveExecutor(h.clock)
	require.NoError(t, err)
	var turn cooldownTurn
	turn.result, turn.err = exec.Run(context.Background(),
		inference.InvocationRequest{RequestID: "synthetic-turn"},
		fakePlan{selected: targets[0], alternatives: targets[1:]},
		dispatch.Transport{
			Prepare: prepare,
			DeploymentKeyed: func(ctx context.Context) bool {
				if h.attemptCreds != nil {
					return h.attemptCreds(ctx) == nil
				}
				return requestcontext.CredentialsFromContext(ctx) == nil
			},
			Attempt: func(ctx context.Context, attempt dispatch.Attempt, client providers.Client) error {
				turn.attempted = append(turn.attempted, attempt.Target.Provider)
				err := client.Proxy(ctx, router.Decision{Model: attempt.Target.UpstreamID, Provider: attempt.Target.Provider}, providers.PreparedRequest{}, nil, nil)
				if err == nil {
					turn.served = append(turn.served, attempt.Target.Provider)
				}
				return err
			},
		})
	return turn
}

func TestBindingCooldown_DeploymentKeyedModelNotFoundSkipsBindingUntilTTL(t *testing.T) {
	h := newCooldownHarness(t, deadModelNotFound())
	require.True(t, providers.IsUpstreamModelNotFoundBody(h.a.err), "fixture must identify the model as not found")

	turn1 := h.turn(t, nil)
	require.NoError(t, turn1.err)
	assert.Equal(t, []string{cooldownProviderA, cooldownProviderB}, turn1.attempted, "turn 1 tries A once, then fails over to B")
	assert.Equal(t, []string{cooldownProviderB}, turn1.served, "exactly one usage record, on B")
	assert.Equal(t, cooldownProviderB, turn1.result.Outcome.ServedTarget.Provider)
	assert.Equal(t, 2, turn1.result.Outcome.AttemptCount)
	assert.True(t, h.health.Struck(cooldownProviderA, cooldownUpstreamA), "a deployment-keyed 404 model_not_found strikes A")
	assert.False(t, h.health.Struck(cooldownProviderB, cooldownUpstreamB))

	h.clock.Advance(cooldownTTL - time.Second)
	turn2 := h.turn(t, nil)
	require.NoError(t, turn2.err)
	assert.Equal(t, []string{cooldownProviderB}, turn2.attempted, "A must not be attempted during the cooldown")
	assert.Equal(t, []string{cooldownProviderB}, turn2.served, "exactly one usage record, on B")
	assert.Equal(t, 1, turn2.result.Outcome.AttemptCount)
	assert.Equal(t, 1, h.a.calls)

	h.clock.Advance(2 * time.Second)
	assert.False(t, h.health.Struck(cooldownProviderA, cooldownUpstreamA), "the strike expires after the TTL")
	turn3 := h.turn(t, nil)
	require.NoError(t, turn3.err)
	assert.Equal(t, []string{cooldownProviderA, cooldownProviderB}, turn3.attempted, "A is probed once after the TTL")
	assert.Equal(t, []string{cooldownProviderB}, turn3.served, "exactly one usage record, on B")
	assert.Equal(t, 2, h.a.calls)

	h.clock.Advance(cooldownTTL - time.Second)
	assert.True(t, h.health.Struck(cooldownProviderA, cooldownUpstreamA), "the failed probe strikes A again with a fresh TTL")
	turn4 := h.turn(t, nil)
	require.NoError(t, turn4.err)
	assert.Equal(t, []string{cooldownProviderB}, turn4.attempted)
	assert.Equal(t, []string{cooldownProviderB}, turn4.served)
	assert.Equal(t, 2, h.a.calls)
	assert.Equal(t, 4, h.b.calls, "B serves every turn exactly once")
}

// modelAccessNotFound mirrors the subscription model-access 404 fixture.
func modelAccessNotFound() error {
	return &providers.UpstreamErrorResponse{
		Status: http.StatusNotFound,
		Body:   []byte(`{"error":{"code":"model_not_found","param":"model"}}`),
	}
}

func TestBindingCooldown_CustomerCredentialModelNotFoundDoesNotStrike(t *testing.T) {
	cases := map[string]*requestcontext.Credentials{
		"byok": {APIKey: []byte("synthetic-byok-key"), Source: requestcontext.SourceBYOK},
		"customer gateway": {
			APIKey:  []byte("synthetic-gateway-token"),
			Source:  requestcontext.SourceBYOK,
			BaseURL: "https://gateway.example.test/v1",
		},
		"client key":           {APIKey: []byte("synthetic-client-key"), Source: requestcontext.SourceClient},
		"subscription":         requestcontext.SubscriptionCredsFromToken(requestcontext.SubscriptionTokenPrefix + "01-synthetic"),
		"subscription overage": {APIKey: []byte("synthetic-overage-key"), Source: requestcontext.SourceSubscriptionOverage},
		"codex subscription":   requestcontext.CodexSubscriptionCreds("synthetic-oauth-token", "synthetic-account"),
	}
	for name, creds := range cases {
		t.Run(name, func(t *testing.T) {
			require.NotNil(t, creds)
			for _, fixture := range []error{bodylessNotFound(), modelAccessNotFound()} {
				h := newCooldownHarness(t, fixture)
				prepare := func(ctx context.Context, attempt dispatch.Attempt) (context.Context, error) {
					if attempt.Target.Provider == cooldownProviderA {
						return requestcontext.WithCredentials(ctx, creds), nil
					}
					return ctx, nil
				}
				turn1 := h.turn(t, prepare)
				require.NoError(t, turn1.err)
				assert.Equal(t, []string{cooldownProviderB}, turn1.served)
				assert.False(t, h.health.Struck(cooldownProviderA, cooldownUpstreamA), "a 404 on a customer-funded attempt must not strike the binding")

				turn2 := h.turn(t, prepare)
				require.NoError(t, turn2.err)
				assert.Equal(t, []string{cooldownProviderA, cooldownProviderB}, turn2.attempted)
			}
		})
	}
}

func TestBindingCooldown_LeasedSubscriptionAttemptDoesNotStrike(t *testing.T) {
	h := newCooldownHarness(t, modelAccessNotFound())
	leased := requestcontext.SubscriptionCredsFromToken(requestcontext.SubscriptionTokenPrefix + "01-synthetic-leased")
	h.attemptCreds = func(context.Context) *requestcontext.Credentials { return leased }

	turn1 := h.turn(t, nil)
	require.NoError(t, turn1.err)
	assert.False(t, h.health.Struck(cooldownProviderA, cooldownUpstreamA), "the leased account's credential, not the deployment context, decides the strike")
	turn2 := h.turn(t, nil)
	require.NoError(t, turn2.err)
	assert.Equal(t, []string{cooldownProviderA, cooldownProviderB}, turn2.attempted)
}

func TestBindingCooldown_OtherFailuresDoNotStrike(t *testing.T) {
	cases := map[string]error{
		"buffered 503":                &providers.UpstreamErrorResponse{Status: http.StatusServiceUnavailable},
		"buffered 429":                &providers.UpstreamErrorResponse{Status: http.StatusTooManyRequests},
		"buffered 400":                &providers.UpstreamErrorResponse{Status: http.StatusBadRequest},
		"unbuffered 404 status error": &providers.UpstreamStatusError{Status: http.StatusNotFound},
		"bodyless buffered 404":       bodylessNotFound(),
		"non-model buffered 404":      &providers.UpstreamErrorResponse{
			Status: http.StatusNotFound,
			Body:   []byte(`{"error":{"type":"not_found_error","message":"resource missing"}}`),
		},
		"transport error":             errors.New("synthetic connection reset"),
	}
	for name, fixture := range cases {
		t.Run(name, func(t *testing.T) {
			require.False(t, providers.IsUpstreamModelNotFoundBody(fixture))
			h := newCooldownHarness(t, fixture)
			h.turn(t, nil)
			assert.False(t, h.health.Struck(cooldownProviderA, cooldownUpstreamA))

			turn2 := h.turn(t, nil)
			require.NotEmpty(t, turn2.attempted)
			assert.Equal(t, cooldownProviderA, turn2.attempted[0], "A keeps its place when the failure is not model_not_found")
		})
	}
}

func TestBindingCooldown_SingleBindingModelKeepsItsBinding(t *testing.T) {
	h := newCooldownHarness(t, deadModelNotFound(), cooldownBindingA)
	turn1 := h.turn(t, nil)
	require.Error(t, turn1.err)

	turn2 := h.turn(t, nil)
	assert.Equal(t, []string{cooldownProviderA}, turn2.attempted, "the only binding is still attempted")
	assert.Equal(t, 2, h.a.calls)
}

func TestBindingHealth_UsableKeepsPoolNonEmpty(t *testing.T) {
	clock := &cooldownClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	health := dispatch.NewBindingHealth(cooldownTTL, clock.Now)

	health.Strike(cooldownProviderA, cooldownUpstreamA)
	assert.Equal(t, []catalog.ProviderBinding{cooldownBindingA},
		health.UsableForTest(cooldownModel, []catalog.ProviderBinding{cooldownBindingA}), "single struck binding is kept")

	health.Strike(cooldownProviderB, cooldownUpstreamB)
	all := []catalog.ProviderBinding{cooldownBindingA, cooldownBindingB}
	assert.Equal(t, all, health.UsableForTest(cooldownModel, all), "all struck keeps the original order")
	assert.Empty(t, health.UsableForTest(cooldownModel, nil))
}

func TestBindingHealth_StruckSelectedArmUsesNextBinding(t *testing.T) {
	clock := &cooldownClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	health := dispatch.NewBindingHealth(cooldownTTL, clock.Now)
	health.Strike(cooldownProviderB, cooldownUpstreamB)

	selectedFirst := []catalog.ProviderBinding{cooldownBindingB, cooldownBindingA}
	assert.Equal(t, []catalog.ProviderBinding{cooldownBindingA}, health.UsableForTest(cooldownModel, selectedFirst))
}

func TestBindingHealth_UpstreamIDsOnSameProviderAreIndependent(t *testing.T) {
	clock := &cooldownClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	health := dispatch.NewBindingHealth(cooldownTTL, clock.Now)
	first := catalog.ProviderBinding{Provider: cooldownProviderA, UpstreamID: "synthetic/upstream-a-1"}
	second := catalog.ProviderBinding{Provider: cooldownProviderA, UpstreamID: "synthetic/upstream-a-2"}

	health.Strike(first.Provider, first.UpstreamID)
	assert.True(t, health.Struck(first.Provider, first.UpstreamID))
	assert.False(t, health.Struck(second.Provider, second.UpstreamID), "a strike is keyed by (provider, upstream ID)")
	assert.Equal(t, []catalog.ProviderBinding{second, cooldownBindingB},
		health.UsableForTest(cooldownModel, []catalog.ProviderBinding{first, second, cooldownBindingB}))
}

func TestBindingHealth_StrikesCatalogIDWhenUpstreamIDEmpty(t *testing.T) {
	clock := &cooldownClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	health := dispatch.NewBindingHealth(cooldownTTL, clock.Now)
	implicit := catalog.ProviderBinding{Provider: cooldownProviderA}

	health.Strike(cooldownProviderA, cooldownModel)
	assert.Equal(t, []catalog.ProviderBinding{cooldownBindingB},
		health.UsableForTest(cooldownModel, []catalog.ProviderBinding{implicit, cooldownBindingB}), "an empty binding UpstreamID resolves to the catalog ID")
}

func TestBindingHealth_NilOrZeroIsNoop(t *testing.T) {
	all := []catalog.ProviderBinding{cooldownBindingA, cooldownBindingB}
	clock := &cooldownClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	for name, health := range map[string]*dispatch.BindingHealth{
		"nil":          nil,
		"zero":         {},
		"disabled TTL": dispatch.NewBindingHealth(0, clock.Now),
	} {
		t.Run(name, func(t *testing.T) {
			assert.NotPanics(t, func() { health.Strike(cooldownProviderA, cooldownUpstreamA) })
			assert.False(t, health.Struck(cooldownProviderA, cooldownUpstreamA))
			assert.Equal(t, all, health.UsableForTest(cooldownModel, all))
		})
	}

	t.Run("engine without binding health", func(t *testing.T) {
		h := newCooldownHarness(t, deadModelNotFound())
		h.engine.SetBindingHealth(nil)
		h.turn(t, nil)
		turn2 := h.turn(t, nil)
		require.NoError(t, turn2.err)
		assert.Equal(t, []string{cooldownProviderA, cooldownProviderB}, turn2.attempted)
	})
}

// twoBindingCatalogModel finds a catalog model whose first two bindings sit on
// distinct providers, so OrderedBindings coverage does not pin a model ID.
func twoBindingCatalogModel(t *testing.T) (string, []catalog.IndexedBinding, map[string]struct{}) {
	t.Helper()
	for _, model := range catalog.Models {
		if len(model.Providers) < 2 || model.Providers[0].Provider == model.Providers[1].Provider {
			continue
		}
		available := keyed(model.Providers[0].Provider, model.Providers[1].Provider)
		bindings := catalog.EnumerateBindings(model.ID, available)
		if len(bindings) == 2 && bindings[0].Index == 0 && bindings[1].Index == 1 {
			return model.ID, bindings, available
		}
	}
	t.Fatal("catalog has no model with two bindings on distinct providers")
	return "", nil, nil
}

func TestOrderedBindings_SkipsStruckBindings(t *testing.T) {
	model, bindings, available := twoBindingCatalogModel(t)
	first, second := bindings[0], bindings[1]
	clock := &cooldownClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}

	t.Run("struck primary is skipped", func(t *testing.T) {
		health := dispatch.NewBindingHealth(cooldownTTL, clock.Now)
		health.Strike(first.Provider, catalog.UpstreamIDFor(model, first.UpstreamID))
		got := dispatch.OrderedBindings(dispatch.BindingRequest{
			Decision:                 router.Decision{Model: model, Provider: first.Provider},
			DeploymentKeyedProviders: available,
			Health:                   health,
		})
		assert.Equal(t, []string{second.Provider}, providersOf(got))
	})

	t.Run("struck selected arm is skipped and the next binding is used", func(t *testing.T) {
		health := dispatch.NewBindingHealth(cooldownTTL, clock.Now)
		selectedUpstream := catalog.UpstreamIDFor(model, second.UpstreamID)
		health.Strike(second.Provider, selectedUpstream)
		got := dispatch.OrderedBindings(dispatch.BindingRequest{
			Decision: router.Decision{
				Model:    model,
				Provider: second.Provider,
				Metadata: &router.RoutingMetadata{
					SelectedArmID:      "synthetic-arm",
					SelectedUpstreamID: selectedUpstream,
					BindingIndex:       second.Index,
				},
			},
			DeploymentKeyedProviders: available,
			Health:                   health,
		})
		assert.Equal(t, []string{first.Provider}, providersOf(got))
	})

	t.Run("struck binding stays for a customer-keyed provider", func(t *testing.T) {
		health := dispatch.NewBindingHealth(cooldownTTL, clock.Now)
		health.Strike(first.Provider, catalog.UpstreamIDFor(model, first.UpstreamID))
		got := dispatch.OrderedBindings(dispatch.BindingRequest{
			Decision:                 router.Decision{Model: model, Provider: first.Provider},
			DeploymentKeyedProviders: available,
			CustomerKeyedProviders:   keyed(first.Provider),
			CallerFundedProviders:    keyed(first.Provider),
			Health:                   health,
		})
		assert.Equal(t, []string{first.Provider, second.Provider}, providersOf(got))
	})

	t.Run("struck binding stays when a subscription serves the routed provider", func(t *testing.T) {
		health := dispatch.NewBindingHealth(cooldownTTL, clock.Now)
		health.Strike(first.Provider, catalog.UpstreamIDFor(model, first.UpstreamID))
		got := dispatch.OrderedBindings(dispatch.BindingRequest{
			Decision:                 router.Decision{Model: model, Provider: first.Provider},
			DeploymentKeyedProviders: available,
			SubscriptionServes:       true,
			CallerFundedProviders:    keyed(first.Provider),
			Health:                   health,
		})
		assert.Equal(t, []string{first.Provider, second.Provider}, providersOf(got))
	})

	t.Run("all struck keeps order", func(t *testing.T) {
		health := dispatch.NewBindingHealth(cooldownTTL, clock.Now)
		health.Strike(first.Provider, catalog.UpstreamIDFor(model, first.UpstreamID))
		health.Strike(second.Provider, catalog.UpstreamIDFor(model, second.UpstreamID))
		got := dispatch.OrderedBindings(dispatch.BindingRequest{
			Decision:                 router.Decision{Model: model, Provider: first.Provider},
			DeploymentKeyedProviders: available,
			Health:                   health,
		})
		assert.Equal(t, []string{first.Provider, second.Provider}, providersOf(got))
	})

	t.Run("nil deployment-keyed providers still returns the struck primary", func(t *testing.T) {
		health := dispatch.NewBindingHealth(cooldownTTL, clock.Now)
		health.Strike(first.Provider, catalog.UpstreamIDFor(model, first.UpstreamID))
		got := dispatch.OrderedBindings(dispatch.BindingRequest{
			Decision: router.Decision{Model: model, Provider: first.Provider},
			Health:   health,
		})
		assert.Equal(t, []string{first.Provider}, providersOf(got))
	})
}

func TestBindingCooldown_TransportWithoutDeploymentKeyedHookDoesNotStrike(t *testing.T) {
	h := newCooldownHarness(t, deadModelNotFound())
	exec, err := h.engine.ResolveExecutor(h.clock)
	require.NoError(t, err)
	_, err = exec.Run(context.Background(), inference.InvocationRequest{RequestID: "synthetic-buffered"},
		fakePlan{selected: inference.Target{CatalogID: cooldownModel, Provider: cooldownProviderA, UpstreamID: cooldownUpstreamA}},
		dispatch.Buffered{Prepare: func(context.Context, dispatch.Attempt) (providers.PreparedRequest, *http.Request, error) {
			return providers.PreparedRequest{}, nil, nil
		}}.Transport())
	require.Error(t, err)
	assert.False(t, h.health.Struck(cooldownProviderA, cooldownUpstreamA))
}
