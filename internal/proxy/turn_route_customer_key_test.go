package proxy

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"testing"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/routingpolicy"

	"github.com/stretchr/testify/assert"
)

const customerKeyRouteModel = "claude-haiku-4-5"

func customerKeyRouteContext() context.Context {
	key := &auth.ExternalAPIKey{Provider: providers.ProviderConcentrateAnthropic, Plaintext: []byte("byok")}
	return context.WithValue(context.Background(), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{key})
}

func customerKeyRoute(mutate func(*routingpolicy.TurnRoute)) routingpolicy.TurnRoute {
	routeRes := routingpolicy.TurnRoute{
		Decision: router.Decision{Model: customerKeyRouteModel, Provider: providers.ProviderAnthropic},
		TranslationEnabledProviders: map[string]struct{}{
			providers.ProviderAnthropic:            {},
			providers.ProviderConcentrateAnthropic: {},
		},
	}
	if mutate != nil {
		mutate(&routeRes)
	}
	return routeRes
}

func TestPreferCustomerKeyProviderMovesToBYOKProvider(t *testing.T) {
	routeRes := customerKeyRoute(nil)
	preferCustomerKeyProvider(customerKeyRouteContext(), slog.Default(), http.Header{}, nil, &routeRes, nil)
	assert.Equal(t, providers.ProviderConcentrateAnthropic, routeRes.Decision.Provider)
}

func TestPreferCustomerKeyProviderRespectsRouteLimits(t *testing.T) {
	cases := map[string]func(*routingpolicy.TurnRoute){
		"translation_excluded": func(r *routingpolicy.TurnRoute) {
			delete(r.TranslationEnabledProviders, providers.ProviderConcentrateAnthropic)
		},
		"no_checked_provider_set": func(r *routingpolicy.TurnRoute) { r.TranslationEnabledProviders = nil },
		"session_disabled": func(r *routingpolicy.TurnRoute) {
			r.SessionDisabledProviders = []string{providers.ProviderConcentrateAnthropic}
		},
		"hard_pinned": func(r *routingpolicy.TurnRoute) { r.HardPinned = true },
		"user_forced": func(r *routingpolicy.TurnRoute) { r.UserForced = true },
		"policy_pin_honoured": func(r *routingpolicy.TurnRoute) {
			r.Decision.Metadata = &router.RoutingMetadata{PolicyPinHonoured: true}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			routeRes := customerKeyRoute(mutate)
			preferCustomerKeyProvider(customerKeyRouteContext(), slog.Default(), http.Header{}, nil, &routeRes, nil)
			assert.Equal(t, providers.ProviderAnthropic, routeRes.Decision.Provider)
		})
	}
}

func TestPreferCustomerKeyProviderSkipsTargetsTheSurfaceRefuses(t *testing.T) {
	routeRes := customerKeyRoute(nil)
	refuse := func(provider string) error {
		if provider == providers.ProviderAnthropic {
			return nil
		}
		return errors.New("surface refuses provider")
	}
	preferCustomerKeyProvider(customerKeyRouteContext(), slog.Default(), http.Header{}, nil, &routeRes, refuse)
	assert.Equal(t, providers.ProviderAnthropic, routeRes.Decision.Provider)
}

func TestBindingsTheSurfaceAcceptsDropsRefusedFallbacks(t *testing.T) {
	bindings := []catalog.ProviderBinding{{Provider: providers.ProviderGoogle}, {Provider: providers.ProviderConcentrate}, {Provider: providers.ProviderGoogle}}
	onlyGoogle := func(provider string) error {
		if provider == providers.ProviderGoogle {
			return nil
		}
		return errors.New("surface refuses provider")
	}
	got := bindingsTheSurfaceAccepts(bindings, onlyGoogle)
	assert.Equal(t, []catalog.ProviderBinding{{Provider: providers.ProviderGoogle}, {Provider: providers.ProviderGoogle}}, got)
	assert.Equal(t, bindings, bindingsTheSurfaceAccepts(bindings, nil))
	assert.Empty(t, bindingsTheSurfaceAccepts([]catalog.ProviderBinding{{Provider: providers.ProviderConcentrate}}, onlyGoogle))
}
