package requestcontext_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

func TestCloudCodeSignInIsAGoogleSubscriptionOnly(t *testing.T) {
	headers := http.Header{requestcontext.CloudCodeAuthorizationHeader: []string{"Bearer google-oauth-token"}}

	google := requestcontext.CloudCodeSubscriptionCreds(headers)
	require.NotNil(t, google)
	assert.True(t, google.OAuth)
	assert.Equal(t, requestcontext.SourceGoogleSubscription, google.Source)
	assert.Equal(t, "google-oauth-token", string(google.APIKey))

	for _, provider := range []string{providers.ProviderAnthropic, providers.ProviderOpenAI, providers.ProviderGoogle} {
		assert.Nil(t, requestcontext.ExtractClientCredentials(provider, headers), provider)
	}
	assert.Nil(t, requestcontext.CloudCodeSubscriptionCreds(http.Header{requestcontext.CloudCodeAuthorizationHeader: []string{"Bearer "}}))
	assert.Nil(t, requestcontext.CloudCodeSubscriptionCreds(http.Header{requestcontext.CloudCodeAuthorizationHeader: []string{"Bearer rk_router-key"}}), "a Router key is never a Google sign-in")
}
