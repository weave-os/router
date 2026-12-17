package proxy

import (
	"context"
	"errors"
	"strings"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/observability/logsafe"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

func afterSubscriptionRotationBudget(ctx context.Context, decision router.Decision, subscriptionAttempts int, rotationErr error) error {
	observability.FromContext(ctx).Warn("Subscription admission budget spent; refusing unproven paid recovery", "model", logsafe.String(decision.Model), "provider", decision.Provider, "budget_ms", credentials.SubscriptionRotationBudget.Milliseconds(), "subscription_account_attempt", subscriptionAttempts, "err", logsafe.Error(rotationErr))
	if credentials.ForcedClaudeClientAppRefused(ctx, decision, nil) {
		return errors.Join(credentials.SubscriptionClientAppRefusal(ctx), rotationErr)
	}
	if errors.Is(rotationErr, credentials.ErrSubscriptionPoolUnavailable) {
		return rotationErr
	}
	return errors.Join(credentials.SubscriptionPoolExhausted(ctx), rotationErr)
}

func recordWinningCredentials(ctx, credentialCtx context.Context) {
	if usage, _ := ctx.Value(credentials.ManagedSubscriptionUsageContextKey{}).(*credentials.ManagedSubscriptionUsage); usage != nil {
		usage.WinningCredentials = requestcontext.CredentialsFromContext(credentialCtx)
		usage.Finished = true
	}
}

func gatewayDeploymentBaseURL(provider string, client providers.Client) string {
	if !providers.IsGateway(provider) {
		return ""
	}
	for client != nil {
		if c, ok := client.(interface{ BaseURL() string }); ok {
			return strings.TrimRight(c.BaseURL(), "/")
		}
		w, ok := client.(interface{ Unwrap() providers.Client })
		if !ok {
			return ""
		}
		client = w.Unwrap()
	}
	return ""
}
