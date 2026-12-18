package proxy

import (
	"context"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/requestcontext"
)

func settlementCredentialsContext(ctx context.Context, fallback func(context.Context) context.Context) context.Context {
	if usage := managedSubscriptionUsageOf(ctx); usage != nil && usage.Finished {
		if usage.WinningCredentials != nil {
			return context.WithValue(ctx, requestcontext.CredentialsContextKey{}, usage.WinningCredentials)
		}
		return credentials.ClearCredentials(ctx)
	}
	return fallback(ctx)
}
