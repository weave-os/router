package credentials_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

const reviewModel = "claude-haiku-5-5"

func TestCustomerCredentialReturnsOnlyTheCustomersOwnKey(t *testing.T) {
	assert.Nil(t, credentials.CustomerCredential(context.Background(), http.Header{}, providers.ProviderAnthropic, reviewModel), "no customer key means no credential, never the deployment key")
	ctx := context.WithValue(context.Background(), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
		{Provider: providers.ProviderAnthropic, Plaintext: []byte("synthetic-anthropic-key")},
	})
	own := credentials.CustomerCredential(ctx, http.Header{}, providers.ProviderAnthropic, reviewModel)
	require.NotNil(t, own)
	assert.Equal(t, "synthetic-anthropic-key", string(own.APIKey))
	assert.Nil(t, credentials.CustomerCredential(ctx, http.Header{}, providers.ProviderOpenAI, reviewModel))
}

func TestCustomerCredentialHonorsTheSubscriptionOptOut(t *testing.T) {
	login := context.WithValue(context.Background(), credentials.AnthropicSubscriptionContextKey{}, claudeToken)
	require.NotNil(t, credentials.CustomerCredential(login, http.Header{}, providers.ProviderAnthropic, reviewModel))
	optedOut := context.WithValue(login, requestcontext.InstallationSubscriptionRoutingDisabledContextKey{}, true)
	assert.Nil(t, credentials.CustomerCredential(optedOut, http.Header{}, providers.ProviderAnthropic, reviewModel), "an installation that turned off subscription routing never has its Claude login used for review")
}
