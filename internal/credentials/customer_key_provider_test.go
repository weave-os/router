package credentials

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/catalog"
)

const customerKeyModel = "claude-haiku-4-5"

func withExternalKeys(keys ...*auth.ExternalAPIKey) context.Context {
	return context.WithValue(context.Background(), ExternalAPIKeysContextKey{}, keys)
}

func providerSet(names ...string) map[string]struct{} {
	out := make(map[string]struct{}, len(names))
	for _, n := range names {
		out[n] = struct{}{}
	}
	return out
}

func TestCustomerKeyProviderMovesToLaterBYOKBinding(t *testing.T) {
	ctx := withExternalKeys(&auth.ExternalAPIKey{Provider: providers.ProviderConcentrateAnthropic, Plaintext: []byte("byok")})
	enabled := providerSet(providers.ProviderAnthropic, providers.ProviderConcentrateAnthropic)

	got, ok := CustomerKeyProvider(ctx, http.Header{}, customerKeyModel, providers.ProviderAnthropic, enabled, 0)

	assert.True(t, ok)
	assert.Equal(t, providers.ProviderConcentrateAnthropic, got)
}

func TestCustomerKeyProviderKeepsRoutedProvider(t *testing.T) {
	aggregator := &auth.ExternalAPIKey{Provider: providers.ProviderConcentrateAnthropic, Plaintext: []byte("byok")}
	enabled := providerSet(providers.ProviderAnthropic, providers.ProviderConcentrateAnthropic)
	cases := map[string]struct {
		ctx     context.Context
		enabled map[string]struct{}
	}{
		"no BYOK keys":            {ctx: context.Background(), enabled: enabled},
		"routed provider has key": {ctx: withExternalKeys(aggregator, &auth.ExternalAPIKey{Provider: providers.ProviderAnthropic, Plaintext: []byte("own")}), enabled: enabled},
		"BYOK provider disabled":  {ctx: withExternalKeys(aggregator), enabled: providerSet(providers.ProviderAnthropic)},
		"undecryptable key":       {ctx: withExternalKeys(&auth.ExternalAPIKey{Provider: providers.ProviderConcentrateAnthropic, CredentialError: assert.AnError}), enabled: enabled},
		"gateway owns routing":    {ctx: withExternalKeys(aggregator, &auth.ExternalAPIKey{Provider: providers.ProviderAnthropicGateway, Plaintext: []byte("gw")}), enabled: enabled},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, ok := CustomerKeyProvider(tc.ctx, http.Header{}, customerKeyModel, providers.ProviderAnthropic, tc.enabled, 0)
			assert.False(t, ok)
		})
	}
}

func TestResolveAndInjectCredentialsDropsBYOKKeyOfAnotherProvider(t *testing.T) {
	ctx := withExternalKeys(&auth.ExternalAPIKey{Provider: providers.ProviderConcentrateAnthropic, Plaintext: []byte("byok")})
	ctx = ResolveAndInjectCredentials(ctx, providers.ProviderConcentrateAnthropic, customerKeyModel, http.Header{})
	assert.Equal(t, requestcontext.SourceBYOK, CredentialsFromContext(ctx).Source)

	ctx = ResolveAndInjectCredentials(ctx, providers.ProviderAnthropic, customerKeyModel, http.Header{})

	assert.Nil(t, CredentialsFromContext(ctx))
}

func TestCustomerKeyProviderSkipsBindingThatCannotFitTheTurn(t *testing.T) {
	ctx := withExternalKeys(&auth.ExternalAPIKey{Provider: providers.ProviderConcentrateAnthropic, Plaintext: []byte("byok")})
	enabled := providerSet(providers.ProviderAnthropic, providers.ProviderConcentrateAnthropic)
	oversized := catalog.ContextWindowForBinding(customerKeyModel, providers.ProviderConcentrateAnthropic) + 1

	_, ok := CustomerKeyProvider(ctx, http.Header{}, customerKeyModel, providers.ProviderAnthropic, enabled, oversized)

	assert.False(t, ok)
}
