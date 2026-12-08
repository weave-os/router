package proxy

import (
	"context"
	"strings"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/routingpolicy"
)

func withCallerModelFunding(ctx context.Context, route routingpolicy.TurnRoute) context.Context {
	ctx = requestcontext.WithCallerModelPassthrough(ctx, route.CallerModelPassthrough)
	return withPickedModelFunding(ctx, route.CallerModelPassthrough, route.Decision.Provider)
}

func withPickedModelFunding(ctx context.Context, servedAsIs bool, provider string) context.Context {
	if isSubagentBehavesAsRoutedTurn(ctx) {
		return credentials.FundOnOwnPlan(ctx, provider)
	}
	if !auth.ClientModelPassthroughFrom(ctx) {
		return ctx
	}
	if !servedAsIs {
		return auth.WithoutClientModelPassthrough(ctx)
	}
	return credentials.FundOnOwnPlan(ctx, provider)
}

func withCodexPickFunding(ctx context.Context, servedModel, provider string) context.Context {
	selected, _, _ := strings.Cut(requestcontext.CodexSelectedModel(ctx), ":")
	if selected == "" || selected != servedModel {
		return ctx
	}
	return credentials.FundOnOwnPlan(ctx, provider)
}
