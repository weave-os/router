package proxy

import (
	"context"
	"log/slog"
	"net/http"
	"time"
	"weave-os/router/internal/observability/logsafe"
	"weave-os/router/internal/routingpolicy"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/telemetry/capture"
	"weave-os/router/internal/telemetry/turnrecord"
	"weave-os/router/internal/translate"

	"github.com/google/uuid"
)

type geminiFinishedTurn struct {
	w                 http.ResponseWriter
	body              []byte
	rateLimit         *dispatch.ThrottleLedger
	log               *slog.Logger
	requestStart      time.Time
	facts             requestcontext.RequestFacts
	inboundLastUser   translate.LastUserMessageInfo
	inboundUserPrompt bool
	responseBuffer    *responseCostBuffer
	feats             translate.RoutingFeatures
	promptText        string
	embedInput        string
	sessionKey        [16]byte
	strategy          router.Strategy
	routeRequest      router.Request
	routeMs           int64
	routeRes          routingpolicy.TurnRoute
	decision          router.Decision
	tt                turntype.TurnType
	stickyHit         bool
	pinTier           string
	pinAgeSec         int64
	reqPricing        catalog.Pricing
	actPricing        catalog.Pricing
	effortServed      dispatch.EffortResolution
	proxyStart        time.Time
	extractor         *telemetry.UsageExtractor
	contentCap        *capture.Writer
	preludeBuf        *preludeBuffer
	primaryDecision   router.Decision
	proxyErr          error
	primaryFailureErr error
	proxyMs           int64
	primaryProvider   string
	finalProvider     string
}

func geminiTurnUsageFor(ctx context.Context, s *Service, t *geminiFinishedTurn) settlementTurnUsage {
	return settlementUsageFor(settlementUsageFacts{
		extractor: t.extractor, routeRes: t.routeRes, requestStart: t.requestStart,
		decisionModel: t.decision.Model, baselineModel: s.baselineFor(ctx, t.feats.Model), historyTruncated: t.routeRequest.HistoryTruncated,
		reqPricing: t.reqPricing, actPricing: t.actPricing, decisionProvider: t.decision.Provider,
		setCostHeaders: t.responseBuffer != nil && t.proxyErr == nil, headers: t.w.Header(),
	})
}

func finishGeminiTurn(ctx context.Context, s *Service, t *geminiFinishedTurn) error {
	usage := geminiTurnUsageFor(ctx, s, t)
	geminiObs := recordGeminiUpstream(ctx, s, t, usage)
	settleGeminiTurn(ctx, s, t, usage, geminiSubscriberTelemetry(ctx, s, t, usage, geminiObs))
	demotionLogFields := strikeGeminiArms(ctx, s, t)
	servedCredentialSource, servedSubscriptionTier := s.servedCredentialLogValues(ctx)
	fields := []any{
		logsafe.Attr("requested_model", t.feats.Model),
		logsafe.Attr("baseline_model", s.baselineFor(ctx, t.feats.Model)),
		logsafe.Attr("decision_model", t.decision.Model),
		logsafe.Attr("decision_provider", t.decision.Provider),
		logsafe.Attr("decision_reason", t.decision.Reason),
		logsafe.Attr("embedded_tokens", len(t.promptText)/4),
		logsafe.Attr("total_input_tokens", t.feats.Tokens),
		logsafe.Attr("has_tools", t.feats.HasTools),
		logsafe.Attr("embed_input", t.embedInput),
		logsafe.Attr("sticky_hit", t.stickyHit),
		logsafe.Attr("pin_tier", t.pinTier),
		logsafe.Attr("turn_type", string(t.tt)),
		logsafe.Attr("route_ms", t.routeMs),
		logsafe.Attr("proxy_ms", t.proxyMs),
		logsafe.Attr("proxy_err", t.proxyErr),
		logsafe.Attr("error_class", classifyTurnError(t.proxyErr, "", 0)),
		logsafe.Attr("failure_owner", turnFailureOwnerFor(ctx, t.proxyErr, classifyTurnError(t.proxyErr, "", 0))),
		logsafe.Attr("upstream_status", upstreamStatus(t.proxyErr)),
		logsafe.Attr("credential_source", servedCredentialSource),
		logsafe.Attr("client_app", requestcontext.CompletionLogClientApp(t.facts.Client)),
		logsafe.Attr("subscription_tier", servedSubscriptionTier),
	}
	extraFields := append(demotionLogFields, plannerLogFields(t.routeRes)...)
	extraFields = append(extraFields, t.rateLimit.CompletionLogFields()...)
	fields = append(fields, logsafe.Fields(extraFields)...)
	t.log.Info("ProxyGeminiGenerateContent complete", fields...)
	s.reportPolicyOutcome(ctx, t.routeRes, t.decision, t.effortServed, t.decision.Provider, false, t.feats.Tokens, usage.in, usage.out, usage.cacheCreation, usage.cacheRead, usage.usageMods, t.routeMs, t.proxyMs, t.proxyErr, nil)
	return t.proxyErr
}

func recordGeminiUpstream(ctx context.Context, s *Service, t *geminiFinishedTurn, usage settlementTurnUsage) observationContext {
	return recordSettlementUpstream(ctx, s, settlementUpstreamFacts{
		facts: t.facts, feats: t.feats, decision: t.decision, spanProvider: t.decision.Provider, finalProvider: t.finalProvider, routeRes: &t.routeRes, sessionKey: t.sessionKey,
		extractor: t.extractor, usage: usage, reqPricing: t.reqPricing, actPricing: t.actPricing,
		proxyMs: t.proxyMs, routeMs: t.routeMs, requestStart: t.requestStart, proxyStart: t.proxyStart, proxyErr: t.proxyErr,
		effortServed: t.effortServed, strategy: t.strategy, callLogBody: t.body, contentCap: t.contentCap,
	})
}

func geminiSubscriberTelemetry(ctx context.Context, s *Service, t *geminiFinishedTurn, usage settlementTurnUsage, geminiObs observationContext) *turnrecord.InsertTelemetryParams {
	var subscriberTelemetry *turnrecord.InsertTelemetryParams
	if t.facts.InstallationID != uuid.Nil {
		credentialKeyPrefix, credentialKeySuffix, credentialSource := s.credentialKeyParts(ctx)
		s.markServedExternalKeyUsed(ctx, t.proxyErr)
		errorClass := classifyTurnError(t.proxyErr, "", 0)
		if errorClass == "" && t.extractor.OutputLimitReached() {
			errorClass = turnrecord.TurnErrorMaxTokens
		}
		telemetryParams := settlementTelemetryRow(ctx, s, settlementRowFacts{
			installationID: t.facts.InstallationID.String(), requestID: t.facts.RequestID, requestStart: t.requestStart,
			requestedModel: t.feats.Model, decision: t.decision, decisionProvider: t.finalProvider,
			contextSnapshot: contextSnapshotJSON(t.w.Header(), t.facts.RequestID, t.feats.Model, t.requestStart, s.clock.Now()),
			stickyHit:       t.stickyHit, pinTier: t.routeRes.PinTier, pinAgeSec: t.pinAgeSec, embedInput: t.embedInput, estimatedInputTokens: int32(t.feats.Tokens),
			usage: usage, reqPricing: t.reqPricing, actPricing: t.actPricing, routeMs: t.routeMs, upstreamLatencyMs: t.proxyMs,
			crossFormat: false, statusErr: t.proxyErr, obs: geminiObs, captureMode: geminiObs.CaptureMode, extractor: t.extractor,
			includeCache1h: false, includeSpeedGeo: false, includeLimitHeaders: false, includeFinishReasons: false, includeToolBlocks: false, includeClassifier: false,
			failoverUsed: boolPtrTrue(t.finalProvider != t.primaryProvider),
			sessionKey:   t.sessionKey[:], role: t.routeRes.PinRole, turnType: string(t.routeRes.TurnType),
			toolResultBytes: toolResultBytesPtr(t.inboundLastUser, t.tt), userPrompt: &t.inboundUserPrompt,
			errorClass: errorClass, failureOwner: turnFailureOwnerFor(ctx, t.proxyErr, errorClass),
			deviceID: t.facts.Client.DeviceID, clientSessionID: t.facts.Client.SessionID, clientApp: t.facts.Client.TelemetryClientApp(),
			credentialKeyPrefix: credentialKeyPrefix, credentialKeySuffix: credentialKeySuffix, credentialSource: credentialSource,
		})
		applyServedTurnTelemetry(ctx, s.strategyPorts, &telemetryParams, t.routeRes, t.decision, t.effortServed)
		subscriberTelemetry = &telemetryParams
	}
	return subscriberTelemetry
}

func settleGeminiTurn(ctx context.Context, s *Service, t *geminiFinishedTurn, usage settlementTurnUsage, subscriberTelemetry *turnrecord.InsertTelemetryParams) {
	state, billable := settlementBilling(ctx, s, settlementBillingFacts{
		responseWriter: t.w, forcedCluster: t.routeRequest.ForceCluster != "",
		requestStart: t.requestStart, finalProvider: t.finalProvider, extractor: t.extractor,
		requestID: t.facts.RequestID, externalID: t.facts.ExternalID, requestedModel: t.feats.Model,
		decision: t.decision, actPricing: t.actPricing, routeRes: t.routeRes, usage: usage,
		proxyErr: t.proxyErr, shadowMode: false,
	})
	settlementFire(ctx, s, subscriberTelemetry, billable, state)
}

func strikeGeminiArms(ctx context.Context, s *Service, t *geminiFinishedTurn) []any {
	return strikeSettlementArms(ctx, s, settlementStrikeFacts{
		run:      !t.routeRes.CallerModelPassthrough,
		strategy: t.strategy, installationID: t.facts.InstallationID, routeRes: t.routeRes, decision: t.decision,
		stickyHit: t.stickyHit, proxyErr: t.proxyErr, committed: committed(t.preludeBuf), finalProvider: t.finalProvider,
		siblingRescueRan: false, primaryModelRescueRan: t.decision.Model != t.primaryDecision.Model, headerTimeoutStrikeRan: false,
		primaryFailureErr: t.primaryFailureErr, rescuedPrimaryErr: nil,
		primaryDecision: t.primaryDecision, rescuedPrimary: router.Decision{},
		subscriptionArmFailureErr: t.primaryFailureErr,
		baselineAttempted:         false, overloadFirst: true,
		includeStrikeRescuedModels: false, includeEvictPin: false, includeExpireDeadArm: false, includeExpireSubscription: false,
		stallOverwriteDemotion: true, repinRefusalObs: nil,
	})
}
