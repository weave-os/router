package credentials

import (
	"context"
	"net/http"
	"slices"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/catalog"
)

func WithExternalKeys(ctx context.Context, keys []*auth.ExternalAPIKey, headers http.Header) context.Context {
	keys = WithSharedSurfaceKeys(keys)
	ctx = context.WithValue(ctx, ExternalAPIKeysContextKey{}, keys)
	return requestcontext.WithForwardedHeaderSnapshot(ctx, keys, headers)
}

func WithSharedSurfaceKeys(keys []*auth.ExternalAPIKey) []*auth.ExternalAPIKey {
	out := slices.Clip(keys)
	for _, key := range keys {
		surface := providers.SharedKeySurface(key.Provider)
		if surface == "" || key.BaseURL != "" || slices.ContainsFunc(out, func(k *auth.ExternalAPIKey) bool { return k.Provider == surface }) {
			continue
		}
		surfaceKey := *key
		surfaceKey.Provider = surface
		surfaceKey.ModelAliases = aliasesBoundTo(key.ModelAliases, surface)
		out = append(out, &surfaceKey)
	}
	return out
}

func aliasesBoundTo(aliases map[string]string, provider string) map[string]string {
	var out map[string]string
	for model, upstream := range aliases {
		if _, ok := catalog.BindingFor(model, provider); !ok {
			continue
		}
		if out == nil {
			out = make(map[string]string, len(aliases))
		}
		out[model] = upstream
	}
	return out
}
