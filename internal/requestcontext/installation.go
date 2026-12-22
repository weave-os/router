package requestcontext

import (
	"context"

	"github.com/google/uuid"
)

func InstallationIDFromContext(ctx context.Context) uuid.UUID {
	raw, _ := ctx.Value(InstallationIDContextKey{}).(string)
	if raw == "" {
		return uuid.Nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil
	}
	return id
}

type UsageBypassConfig struct {
	Enabled   bool
	Threshold *float64
}

func RouteDecisionModelAliasesFromContext(ctx context.Context) map[string]string {
	aliases, _ := ctx.Value(InstallationRouteDecisionModelAliasesContextKey{}).(map[string]string)
	return aliases
}

func WithRouteDecisionModelAliases(ctx context.Context, aliases map[string]string) context.Context {
	return context.WithValue(ctx, InstallationRouteDecisionModelAliasesContextKey{}, aliases)
}

func WithInstallationPreferredProvider(ctx context.Context, provider string) context.Context {
	return context.WithValue(ctx, InstallationPreferredProviderContextKey{}, provider)
}
