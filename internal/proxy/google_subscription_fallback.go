package proxy

import (
	"context"
	"net/http"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

func withGoogleSubscriptionPaidFallback(attempt dispatch.UpstreamAttempt, committed func() bool) dispatch.UpstreamAttempt {
	return func(ctx context.Context, decision router.Decision, upstream dispatch.Upstream) error {
		usage := managedSubscriptionUsageOf(ctx)
		if usage != nil {
			usage.GoogleSignInRetryServedPaid = false
			usage.GoogleSignInRetryCredentials = nil
		}
		err := attempt(ctx, decision, upstream)
		creds := requestcontext.CredentialsFromContext(ctx)
		if err == nil || committed() || ctx.Err() != nil || creds == nil || creds.Source != requestcontext.SourceGoogleSubscription {
			return err
		}
		paidCtx := credentials.ResolveAndInjectCredentials(credentials.ClearCredentials(ctx), decision.Provider, decision.Model, http.Header{})
		if authorize := dispatch.AuthorizationFromContext(paidCtx); authorize != nil && authorize(paidCtx, inference.Target{Provider: decision.Provider, CatalogID: decision.Model}) != nil {
			return err
		}
		if paidAttemptForbidden(paidCtx, requestcontext.CredentialsFromContext(paidCtx)) {
			return err
		}
		paidErr := attempt(paidCtx, decision, upstream)
		if usage != nil && (paidErr == nil || committed()) {
			usage.GoogleSignInRetryServedPaid, usage.GoogleSignInRetryCredentials = true, requestcontext.CredentialsFromContext(paidCtx)
		}
		return paidErr
	}
}
