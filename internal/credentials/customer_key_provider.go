package credentials

import (
	"context"
	"net/http"

	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/catalog"
)

func CustomerKeyProvider(ctx context.Context, headers http.Header, model, routed string, enabled map[string]struct{}) (string, bool) {
	keys := ExternalKeysFromContext(ctx)
	if len(keys) == 0 || len(GatewayProviders(keys)) > 0 || customerFundsProvider(ctx, headers, routed) {
		return "", false
	}
	m, ok := catalog.ByID(model)
	if !ok {
		return "", false
	}
	imageCount := requestcontext.RequestImageCountFromContext(ctx)
	for _, binding := range catalog.RoutableBindings(m) {
		if _, on := enabled[binding.Provider]; !on || !binding.AcceptsImageCount(imageCount) {
			continue
		}
		if UsableBYOK(ctx, binding.Provider) != nil {
			return binding.Provider, true
		}
	}
	return "", false
}

func customerFundsProvider(ctx context.Context, headers http.Header, provider string) bool {
	if UsableBYOK(ctx, provider) != nil {
		return true
	}
	if _, subscribed := SubscriptionServableProviders(ctx, headers)[provider]; subscribed {
		return true
	}
	inbound := inboundClientCredentials(provider, headers)
	return inbound != nil && (inbound.OAuth || !RequestFactsFrom(ctx, headers).RouterKeyed())
}

func UsableBYOKProviders(ctx context.Context) map[string]struct{} {
	var out map[string]struct{}
	for provider := range BuildCredentialsMap(ExternalKeysFromContext(ctx)) {
		if UsableBYOK(ctx, provider) == nil {
			continue
		}
		if out == nil {
			out = make(map[string]struct{})
		}
		out[provider] = struct{}{}
	}
	return out
}
