package proxy

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

func TestGoogleSubscriptionRescueFallsBackToRouterFunding(t *testing.T) {
	ctx := requestcontext.WithCredentials(context.Background(), &requestcontext.Credentials{APIKey: []byte("google-oauth-token"), Source: requestcontext.SourceGoogleSubscription, OAuth: true})

	for _, rescueProvider := range []string{providers.ProviderGoogle, providers.ProviderAnthropic} {
		assert.Nil(t, credentials.CredentialsFromContext(rescueCredentialContext(ctx, rescueProvider)), rescueProvider)
	}
}
