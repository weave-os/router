package entitlement

import (
	"context"

	"weave-os/router/internal/router/eligibility"
)

var planBoundaries = map[Plan]eligibility.Boundary{
	PlanMax:   eligibility.MaxOpenSourceOnly,
	PlanBoost: eligibility.Unrestricted(),
}

var deniesEverything = eligibility.New("unmapped_plan")

func ModelBoundaryFor(plan Plan) eligibility.Boundary {
	boundary, declared := planBoundaries[plan]
	if !declared {
		return deniesEverything
	}
	return boundary
}

type productScope struct {
	plan             Plan
	callerUnresolved bool
}

type productScopeContextKey struct{}

func WithProductScope(ctx context.Context, plan Plan) context.Context {
	return context.WithValue(ctx, productScopeContextKey{}, productScope{plan: plan})
}

func WithUnresolvedCallerProductScope(ctx context.Context, plan Plan) context.Context {
	return context.WithValue(ctx, productScopeContextKey{}, productScope{plan: plan, callerUnresolved: true})
}

func ProductScopeFromContext(ctx context.Context) (Plan, bool) {
	scope, ok := ctx.Value(productScopeContextKey{}).(productScope)
	return scope.plan, ok
}

func UnresolvedCallerPlanFromContext(ctx context.Context) (Plan, bool) {
	scope, ok := ctx.Value(productScopeContextKey{}).(productScope)
	if !ok || !scope.callerUnresolved || !scope.plan.Valid() {
		return "", false
	}
	return scope.plan, true
}

func ModelBoundaryFromContext(ctx context.Context) eligibility.Boundary {
	plan, scoped := ProductScopeFromContext(ctx)
	if !scoped {
		return eligibility.Unrestricted()
	}
	return ModelBoundaryFor(plan)
}
