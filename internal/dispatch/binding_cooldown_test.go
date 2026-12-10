package dispatch_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
)

func bindingNotFound(body string) error {
	return &providers.UpstreamErrorResponse{Status: http.StatusNotFound, Body: []byte(body)}
}

func TestBindingCooldownClassifier(t *testing.T) {
	cases := []struct {
		name        string
		err         error
		consecutive int
		want        bool
	}{
		{name: "model_not_found code", err: bindingNotFound(`{"code":"model_not_found"}`), consecutive: 1, want: true},
		{name: "model_not_found code with generic message", err: bindingNotFound(`{"error":{"code":"model_not_found","message":"Not available"}}`), consecutive: 1, want: true},
		{name: "model not found", err: bindingNotFound(`{"message":"model not found"}`), consecutive: 1, want: true},
		{name: "model does not exist", err: bindingNotFound(`{"error":{"message":"The model does not exist"}}`), consecutive: 1, want: true},
		{name: "generic 404 first strike", err: bindingNotFound(`{"message":"route not found"}`), consecutive: 1},
		{name: "generic 404 second consecutive strike", err: bindingNotFound(`{"message":"route not found"}`), consecutive: 2, want: true},
		{name: "non 404", err: &providers.UpstreamErrorResponse{Status: http.StatusBadGateway, Body: []byte(`{"code":"model_not_found"}`)}, consecutive: 2},
		{name: "unbuffered 404", err: &providers.UpstreamStatusError{Status: http.StatusNotFound}, consecutive: 2},
	}
	now := time.Date(2026, 12, 3, 16, 0, 0, 0, time.UTC)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine := dispatch.NewEngine(nil)
			for attempt := 0; attempt < tc.consecutive; attempt++ {
				engine.ObserveBindingFailure(multiBindingModel, providers.ProviderFireworks, tc.err, now)
			}
			assert.Equal(t, tc.want, engine.CooledProviders(multiBindingModel, now)[providers.ProviderFireworks])
		})
	}
}

func TestBindingCooldownTracksKnownNonGatewayBindings(t *testing.T) {
	engine := dispatch.NewEngine(nil)
	now := time.Date(2026, 12, 3, 16, 0, 0, 0, time.UTC)
	engine.ObserveBindingFailure(multiBindingModel, providers.ProviderFireworks, bindingNotFound(`{"code":"model_not_found"}`), now)
	assert.True(t, engine.CooledProviders(multiBindingModel, now)[providers.ProviderFireworks])
	assert.Empty(t, engine.CooledProviders("unknown-model", now))

	engine.ObserveBindingFailure(multiBindingModel, providers.ProviderAnthropicGateway, bindingNotFound(`{"code":"model_not_found"}`), now)
	assert.Empty(t, engine.CooledProviders(multiBindingModel, now)[providers.ProviderAnthropicGateway])
	engine.ObserveBindingFailure(multiBindingModel, providers.ProviderAnthropic, bindingNotFound(`{"code":"model_not_found"}`), now)
	assert.Empty(t, engine.CooledProviders(multiBindingModel, now)[providers.ProviderAnthropic])

	engine.ClearBinding(multiBindingModel, providers.ProviderFireworks)
	assert.Empty(t, engine.CooledProviders(multiBindingModel, now))

	engine.ObserveBindingFailure(multiBindingModel, providers.ProviderFireworks, bindingNotFound(`{"message":"route not found"}`), now)
	assert.Empty(t, engine.CooledProviders(multiBindingModel, now))
	engine.ObserveBindingFailure(multiBindingModel, providers.ProviderFireworks, bindingNotFound(`{"message":"route not found"}`), now.Add(time.Second))
	assert.True(t, engine.CooledProviders(multiBindingModel, now.Add(time.Second))[providers.ProviderFireworks])
	assert.Empty(t, engine.CooledProviders(multiBindingModel, now.Add(5*time.Minute+time.Second)))
}

func TestBindingCooldownDatedAliasSharesCatalogState(t *testing.T) {
	engine := dispatch.NewEngine(nil)
	now := time.Date(2026, 12, 3, 16, 0, 0, 0, time.UTC)
	alias := multiBindingModel + "-20261203"
	engine.ObserveBindingFailure(alias, providers.ProviderFireworks, bindingNotFound(`{"code":"model_not_found"}`), now)
	assert.True(t, engine.CooledProviders(multiBindingModel, now)[providers.ProviderFireworks])
	engine.ClearBinding(multiBindingModel, providers.ProviderFireworks)
	assert.Empty(t, engine.CooledProviders(alias, now))
}

func TestBindingCooldownGeneric404StreakResets(t *testing.T) {
	engine := dispatch.NewEngine(nil)
	now := time.Date(2026, 12, 3, 16, 0, 0, 0, time.UTC)
	missingRoute := bindingNotFound(`{"message":"route not found"}`)
	engine.ObserveBindingFailure(multiBindingModel, providers.ProviderFireworks, missingRoute, now)
	engine.ObserveBindingFailure(multiBindingModel, providers.ProviderFireworks, &providers.UpstreamStatusError{Status: http.StatusBadGateway}, now)
	engine.ObserveBindingFailure(multiBindingModel, providers.ProviderFireworks, missingRoute, now)
	assert.Empty(t, engine.CooledProviders(multiBindingModel, now))
	engine.ObserveBindingFailure(multiBindingModel, providers.ProviderFireworks, missingRoute, now)
	assert.True(t, engine.CooledProviders(multiBindingModel, now)[providers.ProviderFireworks])
	now = now.Add(5 * time.Minute)
	engine.ObserveBindingFailure(multiBindingModel, providers.ProviderFireworks, missingRoute, now)
	assert.Empty(t, engine.CooledProviders(multiBindingModel, now))
}

func TestOrderedBindingsCoolsOnlyOrderingAndPreservesSingleBindingPaths(t *testing.T) {
	decision := router.Decision{Model: multiBindingModel, Provider: providers.ProviderFireworks}
	cooled := map[string]bool{providers.ProviderFireworks: true}
	keyedProviders := keyed(providers.ProviderFireworks, providers.ProviderOpenRouter)

	t.Run("healthy sibling precedes cooled primary", func(t *testing.T) {
		got := dispatch.OrderedBindings(dispatch.BindingRequest{Decision: decision, DeploymentKeyedProviders: keyedProviders, Cooled: cooled})
		assert.Equal(t, []string{providers.ProviderOpenRouter, providers.ProviderFireworks}, providersOf(got))
	})
	t.Run("all cooled preserves order", func(t *testing.T) {
		got := dispatch.OrderedBindings(dispatch.BindingRequest{Decision: decision, DeploymentKeyedProviders: keyedProviders, Cooled: map[string]bool{providers.ProviderFireworks: true, providers.ProviderOpenRouter: true}})
		assert.Equal(t, []string{providers.ProviderFireworks, providers.ProviderOpenRouter}, providersOf(got))
	})
	t.Run("nil deployment set keeps soft primary", func(t *testing.T) {
		got := dispatch.OrderedBindings(dispatch.BindingRequest{Decision: decision, Cooled: cooled})
		assert.Equal(t, []string{providers.ProviderFireworks}, providersOf(got))
	})
	t.Run("excluded binding stays excluded", func(t *testing.T) {
		got := dispatch.OrderedBindings(dispatch.BindingRequest{Decision: decision, DeploymentKeyedProviders: keyedProviders, Excluded: keyed(providers.ProviderFireworks), Cooled: cooled})
		assert.Equal(t, []string{providers.ProviderOpenRouter}, providersOf(got))
	})
	t.Run("customer keyed sibling retains priority", func(t *testing.T) {
		got := dispatch.OrderedBindings(dispatch.BindingRequest{
			Decision:                 decision,
			DeploymentKeyedProviders: keyedProviders,
			CustomerKeyedProviders:   keyed(providers.ProviderConcentrate),
			Cooled:                   cooled,
		})
		assert.Equal(t, []string{providers.ProviderConcentrate, providers.ProviderOpenRouter, providers.ProviderFireworks}, providersOf(got))
	})
	t.Run("selected cooled arm yields to a healthy sibling", func(t *testing.T) {
		binding, ok := catalog.BindingFor(multiBindingModel, providers.ProviderFireworks)
		require.True(t, ok)
		selected := decision
		selected.Metadata = &router.RoutingMetadata{SelectedArmID: "synthetic-arm", SelectedUpstreamID: catalog.UpstreamIDFor(multiBindingModel, binding.UpstreamID), BindingIndex: 0}
		got := dispatch.OrderedBindings(dispatch.BindingRequest{Decision: selected, DeploymentKeyedProviders: keyedProviders, Cooled: cooled})
		assert.Equal(t, []string{providers.ProviderOpenRouter, providers.ProviderFireworks}, providersOf(got))
		got = dispatch.OrderedBindings(dispatch.BindingRequest{Decision: selected, DeploymentKeyedProviders: keyed(providers.ProviderFireworks), Cooled: cooled})
		assert.Equal(t, []string{providers.ProviderFireworks}, providersOf(got))
	})
	t.Run("image filtering never restores the cooled primary", func(t *testing.T) {
		got := dispatch.OrderedBindings(dispatch.BindingRequest{Decision: router.Decision{Model: imageCappedModel, Provider: providers.ProviderDeepInfra}, DeploymentKeyedProviders: keyed(providers.ProviderDeepInfra, providers.ProviderOpenRouter), Cooled: map[string]bool{providers.ProviderDeepInfra: true}, ImageCount: 17})
		assert.Equal(t, []string{providers.ProviderOpenRouter}, providersOf(got))
	})
	t.Run("known single binding and forced paths stay available", func(t *testing.T) {
		for _, forced := range []bool{false, true} {
			got := dispatch.OrderedBindings(dispatch.BindingRequest{Decision: decision, DeploymentKeyedProviders: keyed(providers.ProviderFireworks), Cooled: cooled, UserForced: forced, ForceModel: forced})
			assert.Equal(t, []string{providers.ProviderFireworks}, providersOf(got))
		}
	})
	t.Run("unknown binding keeps primary fallback", func(t *testing.T) {
		got := dispatch.OrderedBindings(dispatch.BindingRequest{Decision: router.Decision{Model: "synthetic-unknown", Provider: providers.ProviderFireworks}, DeploymentKeyedProviders: keyed(providers.ProviderOpenRouter), Cooled: cooled})
		assert.Equal(t, []string{providers.ProviderFireworks}, providersOf(got))
	})
}
