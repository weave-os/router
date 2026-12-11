package credentials_test

import (
	"context"
	"net/http"
	"testing"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptionlane"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSummarizerCredentials_DropsSubscriptionToken(t *testing.T) {
	// The synthetic summarizer body has no Claude Code identity block, which a
	// subscription token requires — so it must never run on one.
	headers := http.Header{"Authorization": []string{"Bearer sk-ant-oat01-subscription-token"}}
	creds := (&credentials.Brokerage{}).SummarizerCredentials(context.Background(), providers.ProviderAnthropic, headers)
	assert.Nil(t, creds,
		"SummarizerCredentials must decline a subscription OAuth token so the synthetic summary call doesn't 401")
}

func TestSummarizerCredentials_ReturnsBYOK(t *testing.T) {
	ctx := context.WithValue(context.Background(), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
		{Provider: providers.ProviderAnthropic, FundingPriority: auth.FundingPriorityKeyFirst, Plaintext: []byte("sk-ant-api-byok")},
	})
	creds := (&credentials.Brokerage{}).SummarizerCredentials(ctx, providers.ProviderAnthropic, http.Header{})
	require.NotNil(t, creds)
	assert.Equal(t, []byte("sk-ant-api-byok"), creds.APIKey,
		"a real BYOK key is a valid summarizer credential and must be used")
}

func TestSummarizerCredentials_SkipsAKeyOwingAnUnpayableFee(t *testing.T) {
	ctx := context.WithValue(context.Background(), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{{ID: "k", Provider: providers.ProviderAnthropic, Plaintext: []byte("sk-ant-byok")}})
	require.NotNil(t, (&credentials.Brokerage{}).SummarizerCredentials(ctx, providers.ProviderAnthropic, http.Header{}), "a funded turn summarizes on the key")
	unfunded, _ := billing.NewService(nil).WithByokFeeRate(0.05).TripSubscriptionLane(ctx, subscriptionlane.CreditsDepletedCovered)
	assert.Nil(t, (&credentials.Brokerage{}).SummarizerCredentials(unfunded, providers.ProviderAnthropic, http.Header{}),
		"an organization that cannot pay the BYOK fee must not be charged one for a summary")
}

func routerKeyedContext() context.Context {
	return context.WithValue(context.Background(), requestcontext.InstallationIDContextKey{}, uuid.NewString())
}

func TestSummarizerCredentials_RouterKeyedIgnoresInboundAPIKey(t *testing.T) {
	b := &credentials.Brokerage{}
	ctx := routerKeyedContext()
	headers := apiKeyHeaders("sk-ant-api-client")
	assert.Nil(t, b.SummarizerCredentials(ctx, providers.ProviderAnthropic, headers),
		"a router-keyed request must not summarize on the caller's inbound provider key")
	assert.False(t, b.RequestUsesNonDeploymentCreds(ctx, headers),
		"an inbound key the router-keyed turn never uses must not keep the summary off the deployment key")
}

func TestSummarizerCredentials_UnkeyedUsesInboundAPIKey(t *testing.T) {
	b := &credentials.Brokerage{}
	headers := apiKeyHeaders("sk-ant-api-client")
	creds := b.SummarizerCredentials(context.Background(), providers.ProviderAnthropic, headers)
	require.NotNil(t, creds)
	assert.Equal(t, []byte("sk-ant-api-client"), creds.APIKey)
	assert.True(t, b.RequestUsesNonDeploymentCreds(context.Background(), headers))
}

func TestSummarizerCredentials_RouterKeyedUsesBYOKNotInboundAPIKey(t *testing.T) {
	ctx := context.WithValue(routerKeyedContext(), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
		{Provider: providers.ProviderAnthropic, Plaintext: []byte("sk-ant-api-byok")},
	})
	b := &credentials.Brokerage{}
	headers := apiKeyHeaders("sk-ant-api-client")
	creds := b.SummarizerCredentials(ctx, providers.ProviderAnthropic, headers)
	require.NotNil(t, creds)
	assert.Equal(t, []byte("sk-ant-api-byok"), creds.APIKey)
	assert.True(t, b.RequestUsesNonDeploymentCreds(ctx, headers))
}

func TestRequestUsesNonDeploymentCreds_RouterKeyedCountsInboundSubscription(t *testing.T) {
	b := &credentials.Brokerage{}
	ctx := routerKeyedContext()
	assert.True(t, b.RequestUsesNonDeploymentCreds(ctx, bearerHeaders("sk-ant-oat01-subscription-token")),
		"a router-keyed turn served on the caller's subscription must not summarize on the deployment key")
	assert.True(t, (&credentials.Brokerage{BYOKOnly: true}).RequestUsesNonDeploymentCreds(ctx, http.Header{}))
	assert.False(t, b.RequestUsesNonDeploymentCreds(ctx, http.Header{}))
}

func TestRequestUsesNonDeploymentCreds_CountsCloudCodeSubscription(t *testing.T) {
	b := &credentials.Brokerage{}
	headers := http.Header{requestcontext.CloudCodeAuthorizationHeader: []string{"Bearer google-oauth-token"}}
	for name, ctx := range map[string]context.Context{"router-keyed": routerKeyedContext(), "unkeyed": context.Background()} {
		assert.True(t, b.RequestUsesNonDeploymentCreds(ctx, headers),
			"%s: a Google turn served on the caller's Cloud Code subscription must not summarize on the deployment key", name)
		assert.Nil(t, b.SummarizerCredentials(ctx, providers.ProviderGoogle, headers),
			"%s: the Cloud Code OAuth token cannot fund the synthetic summarizer call", name)
	}
}
