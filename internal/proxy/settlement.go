package proxy

import (
	"context"
	"net/http"
	"time"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/telemetry/capture"
	"weave-os/router/internal/telemetry/respobserve"
	"weave-os/router/internal/telemetry/turnrecord"
	"weave-os/router/internal/translate"
)

type settlementTurnUsage struct {
	in                  int
	out                 int
	cacheCreation       int
	cacheRead           int
	usageMods           catalog.UsageModifiers
	baselineWarmPrefill int
	requestedInputCost  float64
}

type settlementUsageFacts struct {
	extractor        *telemetry.UsageExtractor
	routeRes         routingpolicy.TurnRoute
	requestStart     time.Time
	decisionModel    string
	baselineModel    string
	historyTruncated bool
	reqPricing       catalog.Pricing
	actPricing       catalog.Pricing
	decisionProvider string
	setCostHeaders   bool
	headers          http.Header
}

func settlementUsageFor(f settlementUsageFacts) settlementTurnUsage {
	in, out := f.extractor.Tokens()
	cacheCreation, cacheRead := f.extractor.CacheTokens()
	usageMods := f.extractor.UsageModifiers()
	baselineWarmPrefill := baselineWarmPrefillTokens(f.routeRes, f.requestStart, cacheCreation, cacheRead, f.decisionModel, f.baselineModel, f.historyTruncated)
	requestedInputCost := catalog.CounterfactualInputCost(in, cacheCreation, cacheRead, baselineWarmPrefill, f.reqPricing, f.decisionProvider, usageMods)
	if f.setCostHeaders {
		setRouterCostHeaders(f.headers, routerResponseCostFromPricing(f.actPricing, f.decisionProvider, in, out, cacheCreation, cacheRead, usageMods))
	}
	return settlementTurnUsage{in: in, out: out, cacheCreation: cacheCreation, cacheRead: cacheRead, usageMods: usageMods, baselineWarmPrefill: baselineWarmPrefill, requestedInputCost: requestedInputCost}
}

type settlementUpstreamFacts struct {
	extendedAttrs bool
	taskArm       taskArmTurn
	respSummary   translate.ResponseSummary
	refusal       *respobserve.RefusalObserver
	fastServed    bool
	crossFormat   bool
	facts         requestcontext.RequestFacts
	feats         translate.RoutingFeatures
	decision      router.Decision
	spanProvider  string
	finalProvider string
	routeRes      *routingpolicy.TurnRoute
	sessionKey    [16]byte
	extractor     *telemetry.UsageExtractor
	usage         settlementTurnUsage
	reqPricing    catalog.Pricing
	actPricing    catalog.Pricing
	proxyMs       int64
	routeMs       int64
	requestStart  time.Time
	proxyStart    time.Time
	proxyErr      error
	effortServed  dispatch.EffortResolution
	strategy      router.Strategy
	dispatch      *upstreamSpanDispatch
	shadowMode    bool
	deferCallLog  bool
	callLogBody   []byte
	contentCap    *capture.Writer
}

func recordSettlementUpstream(ctx context.Context, s *Service, f settlementUpstreamFacts) observationContext {
	settleAbandonedAttempt(ctx, f.proxyErr, f.usage)
	builder, obs := recordUpstreamSpan(ctx, s.clock, upstreamSpan{
		extendedAttrs: f.extendedAttrs, taskArm: f.taskArm, respSummary: f.respSummary, refusal: f.refusal, fastServed: f.fastServed, crossFormat: f.crossFormat,
		facts: f.facts, feats: f.feats, decision: f.decision, provider: f.spanProvider, routeRes: f.routeRes, sessionKey: f.sessionKey,
		extractor: f.extractor, inputTokens: f.usage.in, outputTokens: f.usage.out, cacheCreation: f.usage.cacheCreation, cacheRead: f.usage.cacheRead, usageMods: f.usage.usageMods,
		requestedInputCost: f.usage.requestedInputCost, baselineWarmPrefill: f.usage.baselineWarmPrefill, reqPricing: f.reqPricing, actPricing: f.actPricing,
		subscriptionServed: s.costNeutralSubscriptionServed(ctx), proxyMs: f.proxyMs, requestStart: f.requestStart, proxyStart: f.proxyStart, proxyErr: f.proxyErr,
		effortServed: f.effortServed, captureMode: s.effectiveCaptureMode(ctx), strategyPorts: s.strategyPorts, strategy: f.strategy,
		subscriptionAttrs: func(b *telemetry.AttrBuilder) {
			s.applySubscriptionSpanTelemetry(ctx, b, f.feats.Model, f.decision.Model)
		},
		dispatch: f.dispatch,
	})
	if f.deferCallLog {
		recordSettlementDeferredCallLog(ctx, s, f, builder)
	} else {
		if !f.shadowMode {
			respBody, respTrunc := capturedResponse(f.contentCap)
			callLogBase := append(builder.Build(), workMetadataAttrs(ctx, f.facts.Headers)...)
			s.recordCallLog(ctx, callLogBase, f.routeMs, f.proxyErr, f.callLogBody, respBody, respTrunc)
		}
		telemetry.Flush(ctx)
	}
	if !f.shadowMode {
		s.recordTurnUsage(ctx, withServedCacheWriteTTL(*f.routeRes, f.extractor), f.finalProvider, f.decision.ServedIdentity(), f.usage.in, f.usage.out, f.usage.cacheCreation, f.usage.cacheRead, f.extractor.OutputLimitReached())
		clearRecoveredCooldown(ctx, s, *f.routeRes, f.decision.Model, f.proxyErr)
	}
	return obs
}

func recordSettlementDeferredCallLog(ctx context.Context, s *Service, f settlementUpstreamFacts, builder *telemetry.AttrBuilder) {
	callLogBase := append(builder.Build(), workMetadataAttrs(ctx, f.facts.Headers)...)
	emitCallLog := func() {
		reqBody := f.callLogBody
		if h := deferredCallLogFrom(ctx); h != nil && h.requestBody != nil {
			reqBody = h.requestBody
		}
		respBody, respTrunc := capturedResponse(f.contentCap)
		s.recordCallLog(ctx, callLogBase, f.routeMs, f.proxyErr, reqBody, respBody, respTrunc)
		telemetry.Flush(ctx)
	}
	if h := deferredCallLogFrom(ctx); h != nil {
		h.fn = emitCallLog
	} else {
		emitCallLog()
	}
}

type settlementBillingFacts struct {
	requestID      string
	externalID     string
	requestedModel string
	decision       router.Decision
	actPricing     catalog.Pricing
	routeRes       routingpolicy.TurnRoute
	usage          settlementTurnUsage
	proxyErr       error
	shadowMode     bool
}

func settlementBilling(ctx context.Context, s *Service, f settlementBillingFacts) (subscriberSettlementState, bool) {
	settleAbandonedAttempt(ctx, f.proxyErr, f.usage)
	billable := turnUsageBillable(ctx, f.proxyErr, f.usage.in, f.usage.out, f.usage.cacheCreation, f.usage.cacheRead)
	var state subscriberSettlementState
	if billable && !f.shadowMode {
		state = s.emitBilling(ctx, f.requestID, f.externalID, f.requestedModel, f.decision, f.actPricing, f.routeRes, f.usage.in, f.usage.out, f.usage.cacheCreation, f.usage.cacheRead, f.usage.usageMods)
	}
	return state, billable
}

func settlementFire(ctx context.Context, s *Service, row *turnrecord.InsertTelemetryParams, billable bool, state subscriberSettlementState) {
	if row != nil {
		applyTelemetrySettlement(row, billable, state)
		s.fireTelemetry(ctx, *row)
	}
}
