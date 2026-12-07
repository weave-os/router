package credentials

import (
	"context"
	"net/http"
	"slices"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

func WithExternalKeys(ctx context.Context, keys []*auth.ExternalAPIKey, headers http.Header) context.Context {
	keys = WithSharedSurfaceKeys(keys)
	ctx = context.WithValue(ctx, ExternalAPIKeysContextKey{}, keys)
	return requestcontext.WithForwardedHeaderSnapshot(ctx, keys, headers)
}

func WithSharedSurfaceKeys(keys []*auth.ExternalAPIKey) []*auth.ExternalAPIKey {
	if slices.ContainsFunc(keys, func(key *auth.ExternalAPIKey) bool {
		return key.Provider == providers.ProviderConcentrateAnthropic
	}) {
		return keys
	}
	i := slices.IndexFunc(keys, func(key *auth.ExternalAPIKey) bool {
		return key.Provider == providers.ProviderConcentrate && key.BaseURL == ""
	})
	if i < 0 {
		return keys
	}
	messagesKey := *keys[i]
	messagesKey.Provider = providers.ProviderConcentrateAnthropic
	return append(slices.Clip(keys), &messagesKey)
}
