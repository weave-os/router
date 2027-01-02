package proxy

import (
	"context"
	"log/slog"
	"net/http"
	"time"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/telemetry/respobserve"

	"weave-os/router/internal/conversation"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/telemetry/capture"
	"weave-os/router/internal/telemetry/iolog"
	"weave-os/router/internal/telemetry/turnrecord"
	"weave-os/router/internal/translate"

	"github.com/google/uuid"
)

type messagesFinishedTurn struct {
	w                      http.ResponseWriter
	body                   []byte
	facts                  requestcontext.RequestFacts
	requestStart           time.Time
	rateLimit              *dispatch.ThrottleLedger
	log                    *slog.Logger
	env                    *translate.RequestEnvelope
	responseBuffer         *responseCostBuffer
	agentShadowMode        bool
	sessionKey             [16]byte
	feats                  translate.RoutingFeatures
	promptText             string
	embedInput             string
	strategy               router.Strategy
	taskArm                taskArmTurn
	inboundSpiralSignals   conversation.SpiralSignals
	inboundSpiralReasons   []conversation.SpiralReason
	inboundSpiralComputed  bool
	inboundLastUser        translate.LastUserMessageInfo
	inboundUserPrompt      bool
	inboundLatestToolCalls []byte
	overflowEstimate       int
	req                    router.Request
	routeRes               routingpolicy.TurnRoute
	decision               router.Decision
	tt                     turntype.TurnType
	stickyHit              bool
	pinAgeSec              int64
	routeMs                int64
	reqPricing             catalog.Pricing
	actPricing             catalog.Pricing
	opts                   translate.EmitOptions
	effortServed           dispatch.EffortResolution
	contentCap             *capture.Writer
	policyOutcomeCap       *capture.Writer
	preludeBuf             *preludeBuffer
	refusalObs             *respobserve.RefusalObserver
	toolUseObs             *respobserve.ToolUseObserver
	streamCut              *dispatch.StreamCutObserver
	proxyStart             time.Time
	proxyErr               error
	crossFormat            bool
	extractor              *telemetry.UsageExtractor
	respSummary            translate.ResponseSummary
	reqStats               providers.RequestMutationStats
	marker                 string
	fastServed             bool
	rescue                 *dispatch.MessagesRescue
	winnerIdx              int
	finalProvider          string
	proxyMs                int64
}

type messagesTurnUsage struct {
	settlementTurnUsage
	nativeRespSummary    bool
	terminalFinishReason string
	terminalToolUse      respobserve.LastToolUse
	endedOnToolUse       bool
	toolErrorTally       map[string]respobserve.ToolCallTally
}

func finishMessagesTurn(ctx context.Context, s *Service, t *messagesFinishedTurn) error {
	usage := messagesTurnUsageFor(ctx, s, t)
	obs := recordMessagesUpstream(ctx, s, t, usage)
	settleMessagesTurn(ctx, s, t, usage, messagesSubscriberTelemetry(ctx, s, t, usage, obs))
	completeMessagesTurn(ctx, s, t, usage, strikeMessagesArms(ctx, s, t))
	policyRespBody, policyRespTrunc := capturedResponse(t.policyOutcomeCap)
	var policyResp *policyOutcomeResponse
	if t.policyOutcomeCap != nil {
		policyResp = &policyOutcomeResponse{Body: policyRespBody, Truncated: policyRespTrunc}
	}
	if !t.agentShadowMode {
		s.reportPolicyOutcome(ctx, t.routeRes, t.decision, t.effortServed, t.finalProvider, t.fastServed, t.feats.Tokens, usage.in, usage.out, usage.cacheCreation, usage.cacheRead, usage.usageMods, t.routeMs, t.proxyMs, t.proxyErr, policyResp)
	}
	return t.proxyErr
}

func messagesTurnUsageFor(ctx context.Context, s *Service, t *messagesFinishedTurn) messagesTurnUsage {
	if t.refusalObs.Refused && t.respSummary.StopReason == "" {
		t.respSummary.StopReason = respobserve.AnthropicRefusalStopReason
	}

	nativeRespSummary := false
	if t.respSummary.StopReason == "" && s.turnTelemetry.flags.resolveNativeAnthropicResponseSignals(ctx) {
		if stopReason, toolUseBlocks, observed := t.extractor.AnthropicResponse(); observed {
			t.respSummary.UpstreamFinishReason = stopReason
			t.respSummary.StopReason = stopReason
			t.respSummary.ToolUseBlocks = toolUseBlocks
			nativeRespSummary = true
		}
	}
	terminalFinishReason := t.respSummary.UpstreamFinishReason
	if nativeRespSummary {
		terminalFinishReason = ""
	}
	terminalToolUse, endedOnToolUse := t.toolUseObs.Terminal()
	toolErrorTally := respobserve.ToolErrorCounts(t.env.AssistantToolCallOutcomes())

	core := settlementUsageFor(settlementUsageFacts{
		extractor: t.extractor, routeRes: t.routeRes, requestStart: t.requestStart,
		decisionModel: t.decision.Model, baselineModel: s.baselineFor(ctx, t.feats.Model), historyTruncated: t.req.HistoryTruncated,
		reqPricing: t.reqPricing, actPricing: t.actPricing, decisionProvider: t.decision.Provider,
		setCostHeaders: t.responseBuffer != nil && t.proxyErr == nil, headers: t.w.Header(),
	})
	return messagesTurnUsage{settlementTurnUsage: core, nativeRespSummary: nativeRespSummary, terminalFinishReason: terminalFinishReason, terminalToolUse: terminalToolUse, endedOnToolUse: endedOnToolUse, toolErrorTally: toolErrorTally}
}

func recordMessagesUpstream(ctx context.Context, s *Service, t *messagesFinishedTurn, usage messagesTurnUsage) observationContext {
	return recordSettlementUpstream(ctx, s, settlementUpstreamFacts{
		extendedAttrs: true, taskArm: t.taskArm, respSummary: t.respSummary, refusal: t.refusalObs, fastServed: t.fastServed, crossFormat: t.crossFormat,
		facts: t.facts, feats: t.feats, decision: t.decision, spanProvider: t.finalProvider, finalProvider: t.finalProvider, routeRes: &t.routeRes, sessionKey: t.sessionKey,
		extractor: t.extractor, usage: usage.settlementTurnUsage, reqPricing: t.reqPricing, actPricing: t.actPricing,
		proxyMs: t.proxyMs, routeMs: t.routeMs, requestStart: t.requestStart, proxyStart: t.proxyStart, proxyErr: t.proxyErr,
		effortServed: t.effortServed, strategy: t.strategy, shadowMode: t.agentShadowMode, callLogBody: t.body, contentCap: t.contentCap,
		dispatch: &upstreamSpanDispatch{
			primaryProvider: t.rescue.PrimaryProvider, primaryModel: t.rescue.PrimaryModel, fallbackAttempts: t.winnerIdx,
			failoverUsed: t.rescue.FailoverUsed, failoverAttempted: t.rescue.FailoverAttempted,
			surfaceAttrs: func(b *telemetry.AttrBuilder) {
				b.Bool("dispatch.baseline_failover", t.rescue.BaselineFailoverUsed).
					Bool("dispatch.subscription_failover", t.rescue.SubscriptionFailoverUsed).
					Bool("dispatch.sibling_failover", t.rescue.SiblingFailoverUsed).
					Bool("dispatch.early_stop_redo", t.rescue.EarlyStopRedone)
			},
		},
	})
}

func messagesSubscriberTelemetry(ctx context.Context, s *Service, t *messagesFinishedTurn, usage messagesTurnUsage, obs observationContext) *turnrecord.InsertTelemetryParams {
	var subscriberTelemetry *turnrecord.InsertTelemetryParams
	if !t.agentShadowMode && t.facts.InstallationID != uuid.Nil {
		credentialKeyPrefix, credentialKeySuffix, credSource := s.credentialKeyParts(ctx)
		s.markServedExternalKeyUsed(ctx, t.proxyErr)
		degenerateShadow := t.proxyErr == nil && !usage.nativeRespSummary && isDegenerateResponse(usage.out, t.respSummary.ToolUseBlocks, t.respSummary.StopReason, t.respSummary.StopReasonDemoted)
		if degenerateShadow {
			t.log.Info("router.degenerate_shadow",
				"model", t.decision.Model,
				"provider", t.finalProvider,
				"output_tokens", usage.out,
				"tool_use_blocks", t.respSummary.ToolUseBlocks,
				"stop_reason", t.respSummary.StopReason,
				"upstream_finish_reason", t.respSummary.UpstreamFinishReason,
				"would_failover", true,
			)
			if !t.routeRes.CacheShape().PromptSuggestion {
				s.evictPinAfterDegenerateResponse(ctx, t.strategy, t.stickyHit, t.decision.Reason, t.facts.InstallationID, t.routeRes.SessionKey, stickyStateRole(t.routeRes))
			}
		}
		tel := settlementTelemetryRow(ctx, s, settlementRowFacts{
			installationID: t.facts.InstallationID.String(), requestID: t.facts.RequestID, requestStart: t.requestStart,
			requestedModel: t.feats.Model, decision: t.decision, decisionProvider: t.decision.Provider,
			contextSnapshot: contextSnapshotJSONForDecision(t.w.Header(), t.facts.RequestID, t.feats.Model, t.decision.Model, t.decision.Provider, t.requestStart, s.clock.Now()),
			stickyHit:       t.stickyHit, pinTier: t.routeRes.PinTier, pinAgeSec: t.pinAgeSec, embedInput: t.embedInput, estimatedInputTokens: int32(t.feats.Tokens),
			usage: usage.settlementTurnUsage, reqPricing: t.reqPricing, actPricing: t.actPricing, routeMs: t.routeMs, upstreamLatencyMs: t.proxyMs,
			crossFormat: t.crossFormat, statusErr: t.proxyErr, obs: obs, captureMode: obs.CaptureMode, extractor: t.extractor,
			includeCache1h: true, includeSpeedGeo: true, includeLimitHeaders: true, includeFinishReasons: true, includeToolBlocks: true, includeClassifier: true,
			respSummary: t.respSummary, nativeRespSummary: usage.nativeRespSummary,
			lastToolUseName: usage.terminalToolUse.Name, lastToolUseInput: int32PtrIfKnown(int32(usage.terminalToolUse.InputBytes), usage.endedOnToolUse),
			toolErrorCounts:     respobserve.ToolErrorCountsJSON(usage.toolErrorTally),
			autonomyAppendFired: boolPtrOrNil(autonomyAppendFired(t.opts, t.finalProvider)), workspaceAppendFired: boolPtrOrNil(workspaceAppendFired(t.opts, t.finalProvider)),
			failoverUsed: boolPtrTrue(t.rescue.FailoverUsed), failoverAttempted: boolPtrTrue(t.rescue.FailoverAttempted),
			sessionKey: t.sessionKey[:], role: t.routeRes.PinRole, turnType: string(t.routeRes.TurnType),
			toolResultBytes: toolResultBytesPtr(t.inboundLastUser, t.tt), userPrompt: &t.inboundUserPrompt,
			errorClass:           classifyTurnError(t.proxyErr, t.respSummary.StopReason, t.respSummary.InvalidToolArgsBlocks),
			failureOwner:         turnFailureOwnerAfterFinish(ctx, t.proxyErr, classifyTurnError(t.proxyErr, t.respSummary.StopReason, t.respSummary.InvalidToolArgsBlocks), usage.terminalFinishReason),
			latestToolCallCounts: t.inboundLatestToolCalls,
			deviceID:             t.facts.Client.DeviceID, clientSessionID: t.facts.Client.SessionID, clientApp: t.facts.Client.TelemetryClientApp(),
			credentialKeyPrefix: credentialKeyPrefix, credentialKeySuffix: credentialKeySuffix, credentialSource: credSource,
		})
		tel.DegenerateShadow = boolPtrOrNil(degenerateShadow)
		applyServedTurnTelemetry(ctx, s.strategyPorts, &tel, t.routeRes, t.decision, t.effortServed)
		signalTurn := t.tt == turntype.MainLoop || t.tt == turntype.ToolResult
		applyTurnSignalTelemetry(&tel, t.inboundSpiralSignals, t.inboundSpiralReasons,
			t.inboundSpiralComputed && signalTurn,
			obs.TrainingAllowed,
			s.effectiveCaptureMode(ctx))
		applyClientGitContextTelemetry(ctx, &tel, t.routeRes.SessionFirstTurn, t.env.SystemBlocks())
		subscriberTelemetry = &tel
	}
	return subscriberTelemetry
}

func settleMessagesTurn(ctx context.Context, s *Service, t *messagesFinishedTurn, usage messagesTurnUsage, subscriberTelemetry *turnrecord.InsertTelemetryParams) {
	state, billable := settlementBilling(ctx, s, settlementBillingFacts{
		responseWriter: t.w, forcedCluster: t.req.ForceCluster != "",
		requestStart: t.requestStart, finalProvider: t.finalProvider, extractor: t.extractor, taskArm: t.taskArm,
		requestID: t.facts.RequestID, externalID: t.facts.ExternalID, requestedModel: t.feats.Model,
		decision: t.decision, actPricing: t.actPricing, routeRes: t.routeRes, usage: usage.settlementTurnUsage,
		proxyErr: t.proxyErr, shadowMode: t.agentShadowMode,
	})
	settlementFire(ctx, s, subscriberTelemetry, billable, state)
}

func strikeMessagesArms(ctx context.Context, s *Service, t *messagesFinishedTurn) []any {
	primaryModelRescueRan := t.rescue.SiblingRescueRan || t.decision.Model != t.rescue.PrimaryModel
	return strikeSettlementArms(ctx, s, settlementStrikeFacts{
		run:      !t.agentShadowMode && !t.routeRes.CallerModelPassthrough,
		strategy: t.strategy, installationID: t.facts.InstallationID, routeRes: t.routeRes, decision: t.decision,
		stickyHit: t.stickyHit, proxyErr: t.proxyErr, committed: t.preludeBuf.Committed(), finalProvider: t.finalProvider,
		siblingRescueRan: t.rescue.SiblingRescueRan, primaryModelRescueRan: primaryModelRescueRan, headerTimeoutStrikeRan: primaryModelRescueRan,
		primaryFailureErr: t.rescue.PrimaryFailureErr, rescuedPrimaryErr: t.rescue.RescuedPrimaryErr,
		primaryDecision: t.rescue.PrimaryDecision, rescuedPrimary: t.rescue.RescuedPrimary,
		subscriptionArmFailureErr: t.rescue.PrimarySubscriptionArmFailure, deadArmRejected: t.rescue.DeadArmRejected,
		baselineAttempted: t.rescue.BaselineAttempted, overloadFirst: false,
		includeStrikeRescuedModels: true, includeEvictPin: true, includeExpireDeadArm: true, includeExpireSubscription: true,
		stallOverwriteDemotion: false, repinRefusalObs: t.refusalObs,
	})
}

func completeMessagesTurn(ctx context.Context, s *Service, t *messagesFinishedTurn, usage messagesTurnUsage, armStrikeFields []any) {
	iolog.LogToolCallIssues(t.log, t.respSummary.ToolCallIssues, t.decision.Model, t.finalProvider, conversation.ShortSessionKey(t.routeRes.SessionKey))

	if t.preludeBuf.Committed() {
		t.streamCut.NoteCut(t.proxyErr)
	}
	servedCredentialSource, servedSubscriptionTier := s.servedCredentialLogValues(ctx)
	t.log.Info("ProxyMessages complete", append([]any{"requested_model", t.feats.Model, "baseline_model", s.baselineFor(ctx, t.feats.Model), "decision_model", t.decision.Model, "decision_provider", t.decision.Provider, "primary_provider", t.rescue.PrimaryProvider, "primary_model", t.rescue.PrimaryModel, "fallback_attempts", t.winnerIdx, "failover_used", t.rescue.FailoverUsed, "failover_attempted", t.rescue.FailoverAttempted, "subscription_failover", t.rescue.SubscriptionFailoverUsed, "decision_reason", t.decision.Reason, "requested_tier", t.routeRes.RequestedTier.String(), "decision_tier", catalog.TierFor(t.decision.Model).String(), "embedded_tokens", len(t.promptText) / 4, "total_input_tokens", t.feats.Tokens, "context_estimate_tokens", t.overflowEstimate, "has_tools", t.feats.HasTools, "message_count", t.feats.MessageCount, "last_kind", t.feats.LastKind, "last_preview", s.zdrLogField(ctx, t.feats.LastPreview), "embed_input", t.embedInput, "cross_format", t.crossFormat, "sticky_hit", t.stickyHit, "route_ms", t.routeMs, "proxy_ms", t.proxyMs, "proxy_err", t.proxyErr, "error_class", classifyTurnError(t.proxyErr, t.respSummary.StopReason, t.respSummary.InvalidToolArgsBlocks), "failure_owner", turnFailureOwnerAfterFinish(ctx, t.proxyErr, classifyTurnError(t.proxyErr, t.respSummary.StopReason, t.respSummary.InvalidToolArgsBlocks), usage.terminalFinishReason), "upstream_err_body", s.zdrLogField(ctx, providers.UpstreamErrorBodyMessage(t.proxyErr)), "upstream_status", upstreamStatus(t.proxyErr), "upstream_finish_reason", t.respSummary.UpstreamFinishReason, "resp_stop_reason", t.respSummary.StopReason, "resp_refusal", t.refusalObs.Refused, "resp_refusal_category", t.refusalObs.Category, "stop_reason_promoted", t.respSummary.StopReasonPromoted, "tool_use_blocks", t.respSummary.ToolUseBlocks, "invalid_tool_args_blocks", t.respSummary.InvalidToolArgsBlocks, "last_tool_use_name", usage.terminalToolUse.Name, "last_tool_use_input_bytes", usage.terminalToolUse.InputBytes, "ended_on_tool_use", usage.endedOnToolUse, "tool_error_counts", usage.toolErrorTally, "stop_reason_demoted", t.respSummary.StopReasonDemoted, "suppressed_tool_calls", t.respSummary.SuppressedToolCalls, "tool_call_invalid_blocks", len(t.respSummary.ToolCallIssues), "cc_only_tools_stripped", t.reqStats.CCOnlyToolsStripped, "cc_task_reminders_stripped", t.reqStats.CCTaskRemindersStripped, "gemini_reminder_injected", t.reqStats.GeminiReminderInjected, "gemini_validated_tool_mode", t.reqStats.GeminiValidatedToolMode, "resp_output_tokens", t.respSummary.OutputTokens, "resp_reasoning_tokens", t.extractor.ReasoningTokens(), "prelude_committed", t.preludeBuf.Committed(), "routing_marker", t.marker, "prior_served_model", t.routeRes.PriorServedModel, "hard_pinned", t.routeRes.HardPinned, "credential_source", servedCredentialSource, "client_app", requestcontext.CompletionLogClientApp(t.facts.Client), "subscription_tier", servedSubscriptionTier}, append(append(append(armStrikeFields, plannerLogFields(t.routeRes)...), t.streamCut.CompletionLogFields()...), t.rateLimit.CompletionLogFields()...)...)...)
}

func (s *Service) maybeRepinOnRefusal(ctx context.Context, strategy router.Strategy, obs *respobserve.RefusalObserver, sessionKey [sessionpin.SessionKeyLen]byte, role string, served router.Decision) {
	if obs == nil || !obs.Refused {
		return
	}
	s.repinOffRefusingModel(ctx, strategy, sessionKey, role, served, obs.Category, "")
}
