package proxy

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptionlane"
)

func TestSummarizerAccess_DeclinesAKeyOwingAnUnpayableFee(t *testing.T) {
	ctx := context.WithValue(context.Background(), ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{{ID: "k", Provider: providers.ProviderAnthropic, Plaintext: []byte("sk-ant-byok")}})
	access := summarizerAccess{s: &Service{}, headers: http.Header{}}

	_, allowed := access.SummaryContext(ctx, providers.ProviderAnthropic)
	assert.True(t, allowed, "a funded turn summarizes on the key")

	unfunded, _ := billing.NewService(nil).WithByokFeeRate(0.05).TripSubscriptionLane(ctx, subscriptionlane.CreditsDepletedCovered)
	_, allowed = access.SummaryContext(unfunded, providers.ProviderAnthropic)
	assert.False(t, allowed, "an organization that cannot pay the BYOK fee must not be charged one for a summary")
}

func TestSummarizerAccess_RouterKeyedInboundAPIKeyNotForwarded(t *testing.T) {
	ctx := context.WithValue(context.Background(), requestcontext.InstallationIDContextKey{}, testInstallationID)
	headers := http.Header{"X-Api-Key": []string{"sk-ant-api-client"}}
	access := summarizerAccess{s: &Service{}, headers: headers}

	summaryCtx, allowed := access.SummaryContext(ctx, providers.ProviderAnthropic)
	require.True(t, allowed, "a router-keyed turn runs on the deployment key, so its summary may too")
	assert.Nil(t, credentials.CredentialsFromContext(summaryCtx),
		"the summary of a router-keyed request must not be dispatched on the caller's inbound provider key")

	summaryCtx, allowed = access.SummaryContext(context.Background(), providers.ProviderAnthropic)
	require.True(t, allowed)
	unkeyed := credentials.CredentialsFromContext(summaryCtx)
	require.NotNil(t, unkeyed, "a request without a router key keeps summarizing on its own provider key")
	assert.Equal(t, []byte("sk-ant-api-client"), unkeyed.APIKey)
}

func TestSummarizerAccess_RouterKeyedCloudCodeSubscriptionSkipsSummary(t *testing.T) {
	ctx := context.WithValue(context.Background(), requestcontext.InstallationIDContextKey{}, testInstallationID)
	access := summarizerAccess{s: &Service{}, headers: http.Header{requestcontext.CloudCodeAuthorizationHeader: []string{"Bearer google-oauth-token"}}}

	for _, provider := range []string{providers.ProviderAnthropic, providers.ProviderGoogle} {
		_, allowed := access.SummaryContext(ctx, provider)
		assert.False(t, allowed,
			"%s: a turn funded by the caller's Cloud Code subscription must not send its history to the summarizer on the deployment key", provider)
	}
}
