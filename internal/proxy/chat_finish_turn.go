package proxy

import (
	"context"
	"log/slog"
	"net/http"
	"time"
	"weave-os/router/internal/routingpolicy"

	"weave-os/router/internal/conversation"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/telemetry/capture"
	"weave-os/router/internal/telemetry/iolog"
	"weave-os/router/internal/translate"
)

type chatFinishedTurn struct {
	w                       http.ResponseWriter
	body                    []byte
	requestStart            time.Time
	facts                   requestcontext.RequestFacts
	rateLimit               *dispatch.ThrottleLedger
	log                     *slog.Logger
	env                     *translate.RequestEnvelope
	sessionKey              [16]byte
	feats                   translate.RoutingFeatures
	promptText              string
	embedInput              string
	strategy                router.Strategy
	taskArm                 taskArmTurn
	inboundLastUser         translate.LastUserMessageInfo
	inboundUserPromptOpenAI bool
	routeRequest            router.Request
	routeRes                routingpolicy.TurnRoute
	routeMs                 int64
	decision                router.Decision
	tt                      turntype.TurnType
	stickyHit               bool
	pinTier                 string
	pinAgeSec               int64
	reqPricing              catalog.Pricing
	actPricing              catalog.Pricing
	effortServed            dispatch.EffortResolution
	fastServed              bool
	contentCap              *capture.Writer
	marker                  string
	responsesPreludeBuf     *preludeBuffer
	preludeBuf              *preludeBuffer
	proxyStart              time.Time
	proxyErr                error
	crossFormat             bool
	extractor               *telemetry.UsageExtractor
	respSummary             translate.ResponseSummary
	nativeRespSummary       bool
	cyberRefusalSeen        bool
	rescue                  *dispatch.ChatRescue
	winnerIdx               int
	finalProvider           string
	proxyMs                 int64
}

func chatTurnUsageFor(ctx context.Context, s *Service, t *chatFinishedTurn) settlementTurnUsage {
	usage := settlementUsageFor(settlementUsageFacts{
		extractor: t.extractor, routeRes: t.routeRes, requestStart: t.requestStart,
		decisionModel: t.decision.Model, baselineModel: s.baselineFor(ctx, t.feats.Model), historyTruncated: t.routeRequest.HistoryTruncated,
		reqPricing: t.reqPricing, actPricing: t.actPricing, decisionProvider: t.decision.Provider,
		setCostHeaders: !t.env.Stream() && t.proxyErr == nil, headers: t.w.Header(),
	})

	if t.respSummary.StopReason == "" && s.turnTelemetry.flags.resolveNativeOpenAIResponseSignals(ctx) {
		if finishReason, toolCalls, observed := t.extractor.OpenAIChatResponse(); observed {
			t.respSummary.UpstreamFinishReason = finishReason
			t.respSummary.StopReason = finishReason
			t.respSummary.ToolUseBlocks = toolCalls
			t.nativeRespSummary = true
		}
	}
	return usage
}

func finishChatTurn(ctx context.Context, s *Service, t *chatFinishedTurn) error {
	usage := chatTurnUsageFor(ctx, s, t)
	openaiObs := recordChatUpstream(ctx, s, t, usage)
	subscriberSettlement, billable := settlementBilling(ctx, s, settlementBillingFacts{
		responseWriter: t.w, forcedCluster: t.routeRequest.ForceCluster != "",
		requestStart: t.requestStart, finalProvider: t.finalProvider, extractor: t.extractor, taskArm: t.taskArm,
		requestID: t.facts.RequestID, externalID: t.facts.ExternalID, requestedModel: t.feats.Model,
		decision: t.decision, actPricing: t.actPricing, routeRes: t.routeRes, usage: usage,
		proxyErr: t.proxyErr, shadowMode: false,
	})
	armStrikeFields := strikeChatArms(ctx, s, t)
	fireChatTelemetry(ctx, s, t, usage, openaiObs, subscriberSettlement, billable)
	completeChatTurn(ctx, s, t, armStrikeFields)
	s.reportPolicyOutcome(ctx, t.routeRes, t.decision, t.effortServed, t.finalProvider, t.fastServed, t.feats.Tokens, usage.in, usage.out, usage.cacheCreation, usage.cacheRead, usage.usageMods, t.routeMs, t.proxyMs, t.proxyErr, nil)
	return t.proxyErr
}

func recordChatUpstream(ctx context.Context, s *Service, t *chatFinishedTurn, usage settlementTurnUsage) observationContext {
	return recordSettlementUpstream(ctx, s, settlementUpstreamFacts{
		extendedAttrs: true, taskArm: t.taskArm, respSummary: t.respSummary, fastServed: t.fastServed, crossFormat: t.crossFormat,
		facts: t.facts, feats: t.feats, decision: t.decision, spanProvider: t.finalProvider, finalProvider: t.finalProvider, routeRes: &t.routeRes, sessionKey: t.sessionKey,
		extractor: t.extractor, usage: usage, reqPricing: t.reqPricing, actPricing: t.actPricing,
		proxyMs: t.proxyMs, routeMs: t.routeMs, requestStart: t.requestStart, proxyStart: t.proxyStart, proxyErr: t.proxyErr,
		effortServed: t.effortServed, strategy: t.strategy, deferCallLog: true, callLogBody: t.body, contentCap: t.contentCap,
		dispatch: &upstreamSpanDispatch{
			primaryProvider: t.rescue.PrimaryProvider, primaryModel: t.rescue.PrimaryModel, fallbackAttempts: t.winnerIdx,
			failoverUsed: t.rescue.FailoverUsed, failoverAttempted: t.rescue.FailoverAttempted,
			surfaceAttrs: func(b *telemetry.AttrBuilder) {
				b.Bool("dispatch.subscription_failover", t.rescue.CodexFailoverUsed || t.rescue.ClaudeFailoverUsed).
					Bool("dispatch.cyber_refusal_retry", t.rescue.CyberRetryRan).
					Bool("dispatch.sibling_failover", t.rescue.SiblingFailoverUsed)
				if responsesSurface, _ := ctx.Value(responsesSurfaceContextKey{}).(bool); responsesSurface {
					b.String("request.api_surface", string(requestAPISurfaceResponses))
				}
			},
		},
	})
}

func strikeChatArms(ctx context.Context, s *Service, t *chatFinishedTurn) []any {
	primaryModelRescueRan := t.rescue.SiblingRescueRan || t.decision.Model != t.rescue.PrimaryModel
	return strikeSettlementArms(ctx, s, settlementStrikeFacts{
		run:      !t.routeRes.CallerModelPassthrough,
		strategy: t.strategy, installationID: requestcontext.InstallationIDFromContext(ctx), routeRes: t.routeRes, decision: t.decision,
		stickyHit: t.stickyHit, proxyErr: t.proxyErr, committed: committed(t.preludeBuf) || committed(t.responsesPreludeBuf), finalProvider: t.finalProvider,
		siblingRescueRan: t.rescue.SiblingRescueRan, primaryModelRescueRan: primaryModelRescueRan, headerTimeoutStrikeRan: primaryModelRescueRan,
		primaryFailureErr: t.rescue.PrimaryFailureErr, rescuedPrimaryErr: t.rescue.RescuedPrimaryErr,
		primaryDecision: t.rescue.PrimaryDecision, rescuedPrimary: t.rescue.RescuedPrimary,
		subscriptionArmFailureErr: t.rescue.PrimarySubscriptionArmFailure,
		baselineAttempted:         false, overloadFirst: false,
		includeStrikeRescuedModels: true, includeEvictPin: true, includeExpireDeadArm: false, includeExpireSubscription: true,
		stallOverwriteDemotion: false, repinRefusalObs: nil,
	})
}

func fireChatTelemetry(ctx context.Context, s *Service, t *chatFinishedTurn, usage settlementTurnUsage, openaiObs observationContext, subscriberSettlement subscriberSettlementState, billable bool) {
	installationIDOAI, _ := ctx.Value(requestcontext.InstallationIDContextKey{}).(string)
	if installationIDOAI != "" {
		credentialKeyPrefix, credentialKeySuffix, credSource := s.credentialKeyParts(ctx)
		s.markServedExternalKeyUsed(ctx, t.proxyErr)
		telOAI := settlementTelemetryRow(ctx, s, settlementRowFacts{
			installationID: installationIDOAI, requestID: t.facts.RequestID, requestStart: t.requestStart,
			requestedModel: t.feats.Model, decision: t.decision, decisionProvider: t.decision.Provider,
			contextSnapshot: contextSnapshotJSONForDecision(t.w.Header(), t.facts.RequestID, t.feats.Model, t.decision.Model, t.decision.Provider, t.requestStart, s.clock.Now()),
			stickyHit:       t.stickyHit, pinTier: t.routeRes.PinTier, pinAgeSec: t.pinAgeSec, embedInput: t.embedInput, estimatedInputTokens: int32(t.feats.Tokens),
			usage: usage, reqPricing: t.reqPricing, actPricing: t.actPricing, routeMs: t.routeMs, upstreamLatencyMs: t.proxyMs,
			crossFormat: t.crossFormat, statusErr: t.proxyErr, obs: openaiObs, captureMode: openaiObs.CaptureMode, extractor: t.extractor,
			includeCache1h: true, includeSpeedGeo: true, includeLimitHeaders: true, includeFinishReasons: true, includeToolBlocks: true, includeClassifier: true,
			respSummary: t.respSummary, nativeRespSummary: t.nativeRespSummary,
			failoverUsed: boolPtrTrue(t.rescue.FailoverUsed), failoverAttempted: boolPtrTrue(t.rescue.FailoverAttempted),
			sessionKey: t.sessionKey[:], role: t.routeRes.PinRole, turnType: string(t.routeRes.TurnType),
			toolResultBytes: toolResultBytesPtr(t.inboundLastUser, t.tt), userPrompt: &t.inboundUserPromptOpenAI,
			errorClass:   classifyTurnError(t.proxyErr, t.respSummary.StopReason, t.respSummary.InvalidToolArgsBlocks),
			failureOwner: turnFailureOwnerAfterFinish(ctx, t.proxyErr, classifyTurnError(t.proxyErr, t.respSummary.StopReason, t.respSummary.InvalidToolArgsBlocks), t.respSummary.UpstreamFinishReason),
			deviceID:     t.facts.Client.DeviceID, clientSessionID: t.facts.Client.SessionID, clientApp: t.facts.Client.TelemetryClientApp(),
			credentialKeyPrefix: credentialKeyPrefix, credentialKeySuffix: credentialKeySuffix, credentialSource: credSource,
		})
		applyServedTurnTelemetry(ctx, s.strategyPorts, &telOAI, t.routeRes, t.decision, t.effortServed)
		settlementFire(ctx, s, &telOAI, billable, subscriberSettlement)
	}
}

func completeChatTurn(ctx context.Context, s *Service, t *chatFinishedTurn, armStrikeFields []any) {
	if t.cyberRefusalSeen && !t.routeRes.CallerModelPassthrough {
		s.repinOffRefusingModel(ctx, t.strategy, t.routeRes.SessionKey, stickyStateRole(t.routeRes), t.rescue.PrimaryDecision, providers.CyberPolicyErrorCode, t.rescue.PrimaryDecision.Provider)
	}

	iolog.LogToolCallIssues(t.log, t.respSummary.ToolCallIssues, t.decision.Model, t.finalProvider, conversation.ShortSessionKey(t.routeRes.SessionKey))

	servedCredentialSource, servedSubscriptionTier := s.servedCredentialLogValues(ctx)
	t.log.Info("ProxyOpenAIChatCompletion complete", append([]any{"requested_model", t.feats.Model, "baseline_model", s.baselineFor(ctx, t.feats.Model), "decision_model", t.decision.Model, "decision_provider", t.decision.Provider, "primary_provider", t.rescue.PrimaryProvider, "primary_model", t.rescue.PrimaryModel, "fallback_attempts", t.winnerIdx, "failover_used", t.rescue.FailoverUsed, "failover_attempted", t.rescue.FailoverAttempted, "subscription_failover", t.rescue.CodexFailoverUsed || t.rescue.ClaudeFailoverUsed, "decision_reason", t.decision.Reason, "requested_tier", t.routeRes.RequestedTier.String(), "decision_tier", catalog.TierFor(t.decision.Model).String(), "embedded_tokens", len(t.promptText) / 4, "total_input_tokens", t.feats.Tokens, "has_tools", t.feats.HasTools, "embed_input", t.embedInput, "cross_format", t.crossFormat, "sticky_hit", t.stickyHit, "pin_tier", t.pinTier, "turn_type", string(t.tt), "route_ms", t.routeMs, "proxy_ms", t.proxyMs, "proxy_err", t.proxyErr, "error_class", classifyTurnError(t.proxyErr, t.respSummary.StopReason, t.respSummary.InvalidToolArgsBlocks), "failure_owner", turnFailureOwnerAfterFinish(ctx, t.proxyErr, classifyTurnError(t.proxyErr, t.respSummary.StopReason, t.respSummary.InvalidToolArgsBlocks), t.respSummary.UpstreamFinishReason), "upstream_err_body", s.zdrLogField(ctx, providers.UpstreamErrorBodyMessage(t.proxyErr)), "upstream_status", upstreamStatus(t.proxyErr), "upstream_finish_reason", t.respSummary.UpstreamFinishReason, "resp_stop_reason", t.respSummary.StopReason, "stop_reason_promoted", t.respSummary.StopReasonPromoted, "tool_use_blocks", t.respSummary.ToolUseBlocks, "invalid_tool_args_blocks", t.respSummary.InvalidToolArgsBlocks, "tool_call_invalid_blocks", len(t.respSummary.ToolCallIssues), "routing_marker", t.marker, "prior_served_model", t.routeRes.PriorServedModel, "hard_pinned", t.routeRes.HardPinned, "credential_source", servedCredentialSource, "client_app", requestcontext.CompletionLogClientApp(t.facts.Client), "subscription_tier", servedSubscriptionTier}, append(append(armStrikeFields, plannerLogFields(t.routeRes)...), t.rateLimit.CompletionLogFields()...)...)...)
}
