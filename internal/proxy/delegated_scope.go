package proxy

import (
	"context"

	"weave-os/router/internal/auth"
)

// delegatedSessionModelScoped reports whether the verified delegated session
// token carries an allowed_models restriction. Such requests must never be
// sent with provider-managed fallback enabled: the router cannot verify that
// an upstream-side fallback stayed inside the token's model set.
func delegatedSessionModelScoped(ctx context.Context) bool {
	session := auth.DelegatedSessionFrom(ctx)
	return session != nil && len(session.AllowedModels) > 0
}

// serverSideFallbackEnabled gates provider-managed (server-side) fallback for
// one attempt: rescue configuration may enable it, a model-scoped delegated
// session always disables it.
func serverSideFallbackEnabled(ctx context.Context, configured bool) bool {
	return configured && !delegatedSessionModelScoped(ctx)
}
