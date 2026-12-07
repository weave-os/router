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
	stored := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		stored[key.Provider] = struct{}{}
	}
	out := slices.Clip(keys)
	for _, key := range keys {
		surface, ok := providers.SharedKeySurface(key.Provider)
		if !ok || key.BaseURL != "" {
			continue
		}
		if _, exists := stored[surface]; exists {
			continue
		}
		sibling := *key
		sibling.Provider = surface
		out = append(out, &sibling)
		stored[surface] = struct{}{}
	}
	return out
}
