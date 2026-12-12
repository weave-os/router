package proxy

import (
	"context"
	"log/slog"
	"net/http"
	"time"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/telemetry/capture"
	"weave-os/router/internal/telemetry/spans"
	"weave-os/router/internal/translate"
	"weave-os/router/internal/translate/toolcheck"

	"go.opentelemetry.io/otel/trace"
)

type chatTurnDispatch struct {
	s                       *Service
	w                       http.ResponseWriter
	r                       *http.Request
	body                    []byte
	requestStart            time.Time
	facts                   requestcontext.RequestFacts
	rateLimit               *dispatch.ThrottleLedger
	log                     *slog.Logger
	env                     *translate.RequestEnvelope
	sessionKey              [sessionpin.SessionKeyLen]byte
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
	opts                    translate.EmitOptions
	replayedModel           string
	footerEchoed            bool
	responsesBody           []byte
	openAIResponsesEndpoint bool
	isResponsesWriter       bool
	overflowEstimateOAI     int
	outputReserveOAI        int
	responsesEndpointKey    string
	escalationCapture       **capture.Writer
	usageBypass             bool
	decidedAt               time.Time

	bindings             []catalog.ProviderBinding
	contentSink          http.ResponseWriter
	contentCap           *capture.Writer
	marker               string
	responsesWriter      *translate.ResponsesWriter
	isResponses          bool
	responseSwitch       *responseProtocolSwitch
	responsesNotices     *requestNoticeStream
	openAINotices        *requestNoticeStream
	responsesPreludeBuf  *preludeBuffer
	preludeBuf           *preludeBuffer
	sink                 http.ResponseWriter
	makeMarkerSink       func(notice translate.RouterNotice) (http.ResponseWriter, error)
	toolValidator        *toolcheck.Validator
	proxyStart           time.Time
	inferenceParentCtx   context.Context
	inferenceSpan        trace.Span
	proxyErr             error
	crossFormat          bool
	extractor            *telemetry.UsageExtractor
	respSummary          translate.ResponseSummary
	nativeRespSummary    bool
	cyberRetryArmed      bool
	preOutputRescueArmed bool
	cyberRefusalSeen     bool
	attempt              dispatch.UpstreamAttempt
	buildAttempt         modelAttemptBuilder
	rescue               *dispatch.ChatRescue
	winnerIdx            int
	finalProvider        string
	fastServed           bool
	responsesInner       http.ResponseWriter
	firstRouted          bool
	firstRoutedDecorator *translate.NonStreamingTextDecorationWriter
}

func dispatchChatTurn(ctx, credentialCtx context.Context, t *chatTurnDispatch) (context.Context, error) {
	ctx, err := t.bindAndGate(ctx)
	if err != nil {
		return ctx, err
	}
	t.holdResponsesInner()
	fundingCtx, err := t.prepareSinks(ctx, credentialCtx)
	if err != nil {
		releaseUndeliveredFirstRoutedPrompt(ctx, t.s, t.log, t.facts.APIKeyID, t.firstRouted, false)
		return ctx, err
	}
	t.proxyStart = t.s.clock.Now()
	t.inferenceParentCtx = ctx
	ctx, t.inferenceSpan = spans.StartInferenceSpan(ctx, t.decision, clientSessionIDForRequest(ctx, t.env))
	defer t.inferenceSpan.End()
	ctx, err = t.dispatchAttempts(ctx, fundingCtx)
	t.proxyErr = finalizeFirstRoutedDecorator(t.proxyErr, t.firstRoutedDecorator)
	releaseUndeliveredFirstRoutedPrompt(ctx, t.s, t.log, t.facts.APIKeyID, t.firstRouted, firstRoutedDelivered(t.env.Stream(), t.proxyErr, t.preludeBuf, t.firstRoutedDecorator))
	if err != nil {
		return ctx, err
	}
	return t.finish(ctx)
}

func (t *chatTurnDispatch) bindAndGate(ctx context.Context) (context.Context, error) {
	t.bindings = t.s.resolveBindingsForDispatch(ctx, t.decision)
	if t.usageBypass {
		t.bindings = []catalog.ProviderBinding{{Provider: t.decision.Provider}}
	}

	if billing.SubscriptionOnlyFromContext(ctx) && !subscriptionStateModelsEnabled(ctx) {
		if subscriptionOnlyUnservable(ctx, t.decision.Provider, t.decision.Model) {
			released, ok := releaseUnservableLinkedFirst(ctx, t.decision)
			if !ok {
				t.log.Info("Subscription-only request cannot be served on the subscription; refusing",
					"requested_model", t.feats.Model, "external_id", t.facts.ExternalID, "decision_provider", t.decision.Provider)
				return ctx, credentials.SubscriptionOnlyUnavailable(ctx)
			}
			ctx = released
		} else {
			t.bindings = []catalog.ProviderBinding{{Provider: t.decision.Provider}}
		}
	}
	return ctx, nil
}

func (t *chatTurnDispatch) prepareSinks(ctx, credentialCtx context.Context) (context.Context, error) {
	t.firstRouted = claimFirstRoutedPrompt(ctx, t.s, t.log, t.facts.APIKeyID, t.routeRes.TurnType, t.env.StructuredJSONOutput())
	clientSink := t.w
	_, isResponses := t.w.(*translate.ResponsesWriter)
	if !isResponses {
		clientSink, t.firstRoutedDecorator = wrapFirstRoutedResponseSink(t.w, translate.FormatOpenAI, t.env.Stream(), t.firstRouted, t.s.feedbackFooter(ctx, requestcontext.ClientIdentityFrom(ctx).ClientApp, t.routeRes.TurnType, t.footerEchoed))
	}
	clientSink, *t.escalationCapture = t.s.captureEscalationResponse(clientSink, t.routeRes)
	t.contentSink, t.contentCap = t.s.maybeCaptureResponse(ctx, clientSink)

	announcementTurn := announcementTurnFor(t.routeRes, t.replayedModel)
	if announcedModel, ok := ctx.Value(responsesLastAnnouncedModelContextKey{}).(string); ok {
		announcementTurn.PriorServedModel = announcedModel
	}
	t.marker = suppressMarkerIfRequested(ctx, t.r.Header, modelSelectionMarkerForRequest(t.s.strategyPorts, ctx, announcementTurn, routingMarkerFor(announcementTurn), t.decision.Model, ""))
	muteSlowStartFor(ctx, t.routeRes)
	fundingCtx := ctx
	if credentials.CredentialsFromContext(fundingCtx) == nil {
		fundingCtx = credentialCtx
	}
	notice := routerNoticeForDecision(ctx, t.r.Header, t.decision, t.marker)
	notice = addRoutingFundingSource(fundingCtx, seatAdmissionOf(t.s), t.decision.Provider, t.decision.Model, notice)
	t.marker = notice.Text
	notice = withFirstRoutedPromptPrefix(notice, t.firstRouted, t.env.Stream(), isResponses)

	prelude, err := prepareChatResponsesPrelude(ctx, chatResponsesPreludeDeps{
		svc: t.s, responseWriter: t.w, contentSink: t.contentSink, responsesBody: t.responsesBody, openAIResponsesEndpoint: t.openAIResponsesEndpoint,
		handoverInvoked: t.routeRes.Handover.Invoked, turnType: t.routeRes.TurnType, decision: t.decision, facts: t.facts, footerEchoed: t.footerEchoed,
		bindingCount: len(t.bindings), marker: t.marker, notice: notice, stream: t.env.Stream(), firstRouted: t.firstRouted, log: t.log, holdPrelude: t.usageBypass,
	})
	if err != nil {
		return nil, err
	}
	t.responsesBody, t.responsesWriter, t.isResponses, t.responseSwitch = prelude.responsesBody, prelude.responsesWriter, prelude.isResponses, prelude.responseSwitch
	t.responsesNotices, t.responsesPreludeBuf, t.preludeBuf, t.sink, t.makeMarkerSink = prelude.responsesNotices, prelude.responsesPreludeBuf, prelude.preludeBuf, prelude.sink, prelude.makeMarkerSink
	t.openAINotices = prelude.openAINotices

	t.toolValidator = t.env.ToolValidator()
	return fundingCtx, nil
}

func (t *chatTurnDispatch) dispatchAttempts(ctx, fundingCtx context.Context) (context.Context, error) {
	if err := t.buildRescue(ctx, fundingCtx); err != nil {
		return ctx, err
	}
	if t.usageBypass {
		if err := t.dispatchUsageBypass(ctx); err != nil {
			return ctx, err
		}
	} else {
		ctx = t.runRescueChain(ctx)
	}
	t.decision, t.marker, t.proxyErr, t.effortServed = t.rescue.Decision, t.rescue.Marker, t.rescue.ProxyErr, t.rescue.EffortServed
	t.winnerIdx, t.finalProvider = t.rescue.WinnerIdx, t.rescue.FinalProvider
	return ctx, nil
}

func (t *chatTurnDispatch) buildRescue(ctx, fundingCtx context.Context) error {
	attemptDeps := chatAttemptDeps{
		request:              t.r,
		svc:                  t.s,
		isResponses:          t.isResponses,
		responseSwitch:       t.responseSwitch,
		facts:                t.facts,
		responsesNotices:     t.responsesNotices,
		responsesPreludeBuf:  t.responsesPreludeBuf,
		env:                  t.env,
		responseWriter:       t.w,
		responsesBody:        t.responsesBody,
		log:                  t.log,
		fastServed:           &t.fastServed,
		routeRes:             &t.routeRes,
		makeMarkerSink:       t.makeMarkerSink,
		cyberRetryArmed:      &t.cyberRetryArmed,
		preOutputRescueArmed: &t.preOutputRescueArmed,
		extractor:            &t.extractor,
		toolValidator:        t.toolValidator,
		responsesWriter:      t.responsesWriter,
		preludeBuf:           t.preludeBuf,
		sink:                 t.sink,
		respSummary:          &t.respSummary,
		nativeRespSummary:    &t.nativeRespSummary,
		cyberRefusalSeen:     &t.cyberRefusalSeen,
		responsesEndpointKey: t.responsesEndpointKey,
		crossFormat:          &t.crossFormat,
		firstRouted:          t.firstRouted,
	}
	buildProviderAttempt := func(target router.Decision, targetOpts translate.EmitOptions, targetMarker string, fundingCtx context.Context) (dispatch.UpstreamAttempt, error) {
		targetOpts.StripThinkingHistory = targetOpts.StripThinkingHistory || targetOpts.ModelSwitched
		return buildChatAttempt(ctx, attemptDeps, target, routingpolicy.WithForcedTurnPlaceholderSignatures(targetOpts, t.routeRes), targetMarker, fundingCtx)
	}

	t.buildAttempt = t.responseSwitch.wrapBuilder(buildProviderAttempt)
	var attemptBuildErr error
	t.attempt, attemptBuildErr = t.buildAttempt(t.decision, t.opts, t.marker, fundingCtx)
	if attemptBuildErr != nil {
		spans.FinishInferenceSpan(t.inferenceSpan, t.decision, t.decision.Provider, -1, attemptBuildErr)
		return attemptBuildErr
	}

	surfacePurpose := inference.PurposeOpenAIChatCompletions
	if t.isResponsesWriter {
		surfacePurpose = inference.PurposeOpenAIResponses
	}
	t.rescue = &dispatch.ChatRescue{
		RescueChain: &dispatch.RescueChain{
			RescuePorts: rescuePortsFor(t.s), Markers: rescueMarkers{t.s.strategyPorts, t.r.Header, t.routeRes, t.s.credentials.UsageObserver, sessionLeftPlanOf(t.s)},
			HTTPRequest:      t.r,
			Log:              t.log,
			Env:              t.env,
			RouteRes:         rescueTurnOf(t.routeRes),
			Request:          &t.routeRequest,
			Opts:             t.opts,
			ContentSink:      t.contentSink,
			PreludeBuf:       t.preludeBuf,
			Attempt:          t.attempt,
			BuildAttempt:     t.buildAttempt,
			Surface:          surfacePurpose,
			OverflowEstimate: t.overflowEstimateOAI,
			OutputReserve:    t.outputReserveOAI,
			RespSummary:      &t.respSummary,
			Decision:         t.decision,
			Bindings:         t.bindings,
			Marker:           t.marker,
			ProxyErr:         t.proxyErr,
			EffortServed:     t.effortServed,
		},
		IsResponses:          t.isResponses,
		ResponsesPreludeBuf:  t.responsesPreludeBuf,
		CyberRefusalSeen:     &t.cyberRefusalSeen,
		CyberRetryArmed:      &t.cyberRetryArmed,
		PreOutputRescueArmed: &t.preOutputRescueArmed,
	}
	t.rescue.FlushErr = t.rescue.FlushErrAsOpenAI
	return nil
}

func (t *chatTurnDispatch) runRescueChain(ctx context.Context) context.Context {
	t.rescue.ArmCyberRetry(ctx, t.strategy)
	t.rescue.ArmSubscriptionRetries(ctx)
	ctx = t.rescue.ArmRescues(ctx)
	t.rescue.HoldPrimary()
	t.rescue.DispatchPrimary(ctx)
	t.rescue.NotePrimaryFailure(ctx)
	t.rescue.CodexRetry(ctx)
	t.rescue.ClaudeRetry(ctx)
	t.rescue.CyberRetry(ctx)
	t.rescue.SiblingRescue(ctx)
	t.rescue.Finish(ctx)
	return ctx
}

func (t *chatTurnDispatch) finish(ctx context.Context) (context.Context, error) {
	if t.rescue.CodexFailoverUsed {
		ctx = credentials.WithSuppressedCodexSubscription(ctx)
	} else if t.rescue.ClaudeFailoverUsed {
		ctx = credentials.WithSuppressedClaudeSubscription(ctx)
	}
	ctx = t.s.resolveCredentials(ctx, t.finalProvider, t.decision.Model, t.r.Header)

	if t.extractor.Speed() == catalog.SpeedFast {
		t.fastServed = true
	}
	if actBindingPricing, ok := servedPricing(t.finalProvider, t.decision.Model, t.fastServed); ok {
		t.actPricing = actBindingPricing
	}

	proxyMs := t.s.clock.Now().Sub(t.proxyStart).Milliseconds()
	spans.FinishInferenceSpan(t.inferenceSpan, t.decision, t.finalProvider, t.winnerIdx, t.proxyErr)
	ctx = spans.RestoreParentSpan(ctx, t.inferenceParentCtx)

	return ctx, finishChatTurn(ctx, t.s, &chatFinishedTurn{
		w: t.w, body: t.body, requestStart: t.requestStart, facts: t.facts, rateLimit: t.rateLimit, log: t.log, env: t.env, sessionKey: t.sessionKey, feats: t.feats,
		promptText: t.promptText, embedInput: t.embedInput, strategy: t.strategy, taskArm: t.taskArm, inboundLastUser: t.inboundLastUser,
		inboundUserPromptOpenAI: t.inboundUserPromptOpenAI, routeRequest: t.routeRequest, routeRes: t.routeRes, routeMs: t.routeMs, decision: t.decision,
		tt: t.tt, stickyHit: t.stickyHit, pinTier: t.pinTier, pinAgeSec: t.pinAgeSec, reqPricing: t.reqPricing, actPricing: t.actPricing,
		effortServed: t.effortServed, fastServed: t.fastServed, contentCap: t.contentCap, marker: shownRoutingMarker(t.marker, t.openAINotices, t.responsesNotices), responsesPreludeBuf: t.responsesPreludeBuf,
		preludeBuf: t.preludeBuf, proxyStart: t.proxyStart, proxyErr: t.proxyErr, crossFormat: t.crossFormat, extractor: t.extractor,
		respSummary: t.respSummary, nativeRespSummary: t.nativeRespSummary, cyberRefusalSeen: t.cyberRefusalSeen, rescue: t.rescue, winnerIdx: t.winnerIdx,
		finalProvider: t.finalProvider, proxyMs: proxyMs,
	})
}
