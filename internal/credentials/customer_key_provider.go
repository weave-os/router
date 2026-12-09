package credentials

import (
	"context"
	"net/http"

	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/catalog"
)

func CustomerKeyProvider(ctx context.Context, headers http.Header, model, routed string, enabled map[string]struct{}) (string, bool) {
	keys := ExternalKeysFromContext(ctx)
	if len(keys) == 0 || len(GatewayProviders(keys)) > 0 || customerFundsProvider(ctx, headers, routed, model) {
		return "", false
	}
	m, ok := catalog.ByID(model)
	if !ok {
		return "", false
	}
	imageCount := requestcontext.RequestImageCountFromContext(ctx)
	preferred, _ := ctx.Value(requestcontext.InstallationPreferredProviderContextKey{}).(string)
	for _, binding := range catalog.RoutableBindingsPreferring(m, preferred) {
		if _, on := enabled[binding.Provider]; !on || !binding.AcceptsImageCount(imageCount) {
			continue
		}
		if UsableBYOK(ctx, binding.Provider) != nil {
			return binding.Provider, true
		}
	}
	return "", false
}

func customerFundsProvider(ctx context.Context, headers http.Header, provider, model string) bool {
	if UsableBYOK(ctx, provider) != nil || ManagedSubscriptionCanServe(ctx, provider, model) {
		return true
	}
	resolution := Resolve(RequestFactsFrom(ctx, headers), provider, modelSuppression(ctx, model))
	return resolution.Credentials != nil && resolution.Credentials.Source != requestcontext.SourceBYOK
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
