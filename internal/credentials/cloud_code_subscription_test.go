package credentials_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

func TestCloudCodeSignInFundsOnlyGoogle(t *testing.T) {
	facts := requestcontext.RequestFacts{Headers: http.Header{requestcontext.CloudCodeAuthorizationHeader: []string{"Bearer google-oauth-token"}}}

	google := credentials.Resolve(facts, providers.ProviderGoogle, credentials.Suppression{}).Credentials
	require.NotNil(t, google)
	assert.Equal(t, requestcontext.SourceGoogleSubscription, google.Source)

	for _, provider := range []string{providers.ProviderAnthropic, providers.ProviderOpenAI} {
		creds := credentials.Resolve(facts, provider, credentials.Suppression{}).Credentials
		assert.True(t, creds == nil || string(creds.APIKey) != "google-oauth-token", provider)
	}
}

func TestCloudCodeSignInCountsAsCustomerFundingBeforeIngressCopiesIt(t *testing.T) {
	signedIn := http.Header{"Authorization": []string{"Bearer google-oauth-token"}}
	routerKey := http.Header{"Authorization": []string{"Bearer rk_router-key"}}

	assert.True(t, credentials.RequestPresentsCoveringSubscription(t.Context(), signedIn, requestcontext.RoutePathCloudCodeStream))
	assert.False(t, credentials.RequestPresentsCoveringSubscription(t.Context(), routerKey, requestcontext.RoutePathCloudCodeStream))
	assert.False(t, credentials.RequestPresentsCoveringSubscription(t.Context(), signedIn, requestcontext.RoutePathMessages))
}
