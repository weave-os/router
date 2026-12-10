package dispatch

import (
	"context"
	"slices"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/translate"
)

type baselineTarget struct {
	decision     router.Decision
	opts         translate.EmitOptions
	effort       EffortResolution
	fundingCtx   context.Context
	subExhausted bool
}

func (c *RescueChain) armBaseline(ctx context.Context, requestedModel string, rescueBlocked bool) {
	c.BaselineModel = c.Routing.BaselineFor(ctx, requestedModel)
	baselineCatalog, baselineKnown := catalog.ByID(c.BaselineModel)
	_, c.ExplicitRequestedModel = catalog.ByID(c.Request.RequestedModel)
	_, anthropicExcluded := c.Routing.ExcludedProvidersForRequest(ctx)[providers.ProviderAnthropic]
	baselineAllowed := c.Routing.ModelPermittedByAllowlist(ctx, c.BaselineModel) &&
		c.Routing.ModelInRequestSubset(ctx, c.BaselineModel)
	c.BaselineViable = !rescueBlocked &&
		!c.RouteRes.CallerModelPassthrough &&
		!c.Decision.UserForcedModel() &&
		c.Routing.ShouldFailover(ctx) &&
		!c.Funding.PaidFallbackForbidden(ctx, c.BaselineModel) &&
		!anthropicExcluded &&
		!c.Funding.WeaveCreditsCannotFund(ctx, providers.ProviderAnthropic) &&
		baselineAllowed &&
		c.Decision.Provider != providers.ProviderAnthropic &&
		c.BaselineModel != c.Decision.Model &&
		baselineKnown && baselineCatalog.PrimaryProvider() == providers.ProviderAnthropic &&
		c.Routing.SiblingFitsContext(nil, c.BaselineModel, providers.ProviderAnthropic, c.OverflowEstimate, c.Env.SignatureTokenSavings(), c.OutputReserve) &&
		!slices.Contains(c.Overflow.ObservedOverflowModels(ctx), c.BaselineModel)
	c.BaselineEligible = !c.RouteRes.AuthoritativePerTurn && c.BaselineViable
}

func (c *RescueChain) baselineRescueDue() bool {
	err := c.ProxyErr
	if err == nil || c.PreludeBuf.Committed() || c.DeferredErrFlushed {
		return false
	}
	if c.BaselineEligible && (isRetryableDispatchFailure(err) || providers.IsUpstreamModelNotFound(err)) {
		return true
	}
	return c.BaselineViable && (providers.IsUpstreamCapabilityRejection(err) ||
		translate.IsIntrinsicallyIncompatible(err) ||
		providers.IsUpstreamSchemaRejection(err) ||
		providers.IsUpstreamThoughtSignatureRejection(err))
}

func (c *RescueChain) prepareBaseline(ctx context.Context) baselineTarget {
	r := c.HTTPRequest
	routeRes := c.RouteRes
	decision := c.Decision
	decision.Model = c.BaselineModel
	decision.Provider = providers.ProviderAnthropic
	decision.Effort = ""
	opts, effort := c.Attempts.SwitchedOptions(ctx, c.Opts, decision, routeRes.EscalateEffort)
	opts.ModelSwitched = c.Routing.BaseModelOf(routeRes.PriorServedModel) != c.BaselineModel ||
		routeRes.SessionEverSwitched
	fundingCtx := c.Funding.PaidRescueContext(c.Credentials.RescueCredentialContext(ctx, providers.ProviderAnthropic), c.BaselineModel)
	subExhausted := c.Credentials.ClaudeSubscriptionExhausted(ctx, r.Header)
	if subExhausted {
		fundingCtx = credentials.WithSuppressedClaudeSubscription(fundingCtx)
	}
	fundingCtx = c.Credentials.ResolveCredentials(fundingCtx, providers.ProviderAnthropic, c.BaselineModel, r.Header)
	opts.FastMode = c.Attempts.FastMode(fundingCtx, c.BaselineModel, providers.ProviderAnthropic)
	return baselineTarget{decision: decision, opts: opts, effort: effort, fundingCtx: fundingCtx, subExhausted: subExhausted}
}

func (c *RescueChain) startBaselineAttempt(ctx context.Context, target baselineTarget) context.Context {
	c.Log.Warn("Baseline failover: retrying requested model on Anthropic",
		"failed_model", c.Decision.Model,
		"failed_provider", c.PrimaryProvider,
		"baseline_model", c.BaselineModel,
		"err", c.ProxyErr)
	if target.subExhausted {
		ctx = credentials.WithSuppressedClaudeSubscription(ctx)
	}
	c.EffortServed = target.effort
	*c.RespSummary = translate.ResponseSummary{}
	if c.ReqStats != nil {
		*c.ReqStats = providers.RequestMutationStats{}
	}
	return ctx
}

func (c *RescueChain) noteBaselineDispatched(target baselineTarget, bindings []catalog.ProviderBinding) {
	c.SubscriptionPoolFailure = c.Credentials.IsSubscriptionPoolError(c.ProxyErr)
	c.Decision = target.decision
	c.Bindings = bindings
	c.BaselineAttempted = true
	c.BaselineFailoverUsed = c.ProxyErr == nil
}
