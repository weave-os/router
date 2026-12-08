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
)

func TestCustomerCredentialReturnsOnlyTheCustomersOwnKey(t *testing.T) {
	assert.Nil(t, credentials.CustomerCredential(context.Background(), http.Header{}, providers.ProviderAnthropic), "no customer key means no credential, never the deployment key")
	ctx := context.WithValue(context.Background(), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
		{Provider: providers.ProviderAnthropic, Plaintext: []byte("synthetic-anthropic-key")},
	})
	own := credentials.CustomerCredential(ctx, http.Header{}, providers.ProviderAnthropic)
	require.NotNil(t, own)
	assert.Equal(t, "synthetic-anthropic-key", string(own.APIKey))
	assert.Nil(t, credentials.CustomerCredential(ctx, http.Header{}, providers.ProviderOpenAI))
}
