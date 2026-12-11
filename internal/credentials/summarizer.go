package credentials

import (
	"context"
	"net/http"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

func (b *Brokerage) SummarizerCredentials(ctx context.Context, provider string, headers http.Header) *requestcontext.Credentials {
	if provider == "" {
		return nil
	}
	if creds, ok := BuildCredentialsMap(ExternalKeysFromContext(ctx))[provider]; ok {
		if billing.ByokFeeUnpayable(ctx) {
			return nil
		}
		return creds
	}
	if requestRouterKeyed(ctx) {
		return nil
	}
	creds := inboundClientCredentials(provider, headers)
	if creds != nil && creds.OAuth {
		return nil
	}
	return creds
}

func (b *Brokerage) RequestUsesNonDeploymentCreds(ctx context.Context, headers http.Header) bool {
	if requestcontext.CloudCodeSubscriptionCreds(headers) != nil {
		return true
	}
	keys := ExternalKeysFromContext(ctx)
	if requestRouterKeyed(ctx) {
		return b.BYOKOnly || len(keys) > 0 || inboundSubscription(headers)
	}
	return b.UsesNonDeploymentCreds(keys, headers)
}

func requestRouterKeyed(ctx context.Context) bool {
	return requestcontext.RequestFacts{InstallationID: requestcontext.InstallationIDFromContext(ctx)}.RouterKeyed()
}

func inboundSubscription(headers http.Header) bool {
	if client := requestcontext.ExtractClientCredentials(providers.ProviderAnthropic, headers); client != nil && client.OAuth {
		return true
	}
	client := requestcontext.ExtractClientCredentials(providers.ProviderOpenAI, headers)
	return client != nil && client.OAuth
}
