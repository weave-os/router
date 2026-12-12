package proxy

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/translate"
	"weave-os/router/internal/translate/toolcheck"
)

type chatAttemptDeps struct {
	request              *http.Request
	svc                  *Service
	isResponses          bool
	responseSwitch       *responseProtocolSwitch
	facts                requestcontext.RequestFacts
	responsesNotices     *requestNoticeStream
	responsesPreludeBuf  *preludeBuffer
	env                  *translate.RequestEnvelope
	responseWriter       http.ResponseWriter
	responsesBody        []byte
	log                  *slog.Logger
	fastServed           *bool
	routeRes             *routingpolicy.TurnRoute
	makeMarkerSink       func(notice translate.RouterNotice) (http.ResponseWriter, error)
	cyberRetryArmed      *bool
	preOutputRescueArmed *bool
	extractor            **telemetry.UsageExtractor
	toolValidator        *toolcheck.Validator
	responsesWriter      *translate.ResponsesWriter
	preludeBuf           *preludeBuffer
	sink                 http.ResponseWriter
	respSummary          *translate.ResponseSummary
	nativeRespSummary    *bool
	cyberRefusalSeen     *bool
	responsesEndpointKey string
	crossFormat          *bool
	firstRouted          bool
}

func prepareResponsesTargetNotice(ctx context.Context, deps chatAttemptDeps, target router.Decision, targetMarker string, targetNotice translate.RouterNotice, fundingCtx context.Context) error {
	if !deps.isResponses || (targetMarker == "" && !deps.firstRouted) || deps.responseSwitch.passthrough() && !deps.firstRouted && !requestcontext.SupportsResponsesTerminalSurfaces(deps.facts.Client.ClientApp) {
		return nil
	}
	if fundingPending(fundingCtx, seatAdmissionOf(deps.svc), target.Provider, target.Model) {
		targetNotice = deps.responsesNotices.withheldSelection(targetNotice, deps.responsesPreludeBuf)
	}
	if _, err := deps.responsesNotices.prepare(ctx, deps.responsesPreludeBuf, deps.responsesPreludeBuf, translate.FormatOpenAIResponses, deps.env.Stream(), targetNotice); err != nil {
		return fmt.Errorf("emit Responses router notice: %w", err)
	}
	return nil
}

func buildChatAttempt(ctx context.Context, deps chatAttemptDeps, target router.Decision, targetOpts translate.EmitOptions, targetMarker string, fundingCtx context.Context) (dispatch.UpstreamAttempt, error) {
	targetNotice := routerNoticeForDecision(withOwnCodexRejectionNudge(ctx, deps.request.Header, deps.svc.credentials.UsageObserver), deps.request.Header, target, targetMarker)
	targetNotice = withFirstRoutedPromptPrefix(addRoutingFundingSource(fundingCtx, seatAdmissionOf(deps.svc), target.Provider, target.Model, targetNotice), deps.firstRouted, deps.env.Stream(), deps.isResponses)
	if err := prepareResponsesTargetNotice(ctx, deps, target, targetMarker, targetNotice, fundingCtx); err != nil {
		return nil, err
	}
	switch providers.FamilyFor(target.Provider) {
	case providers.FamilyOpenAICompat:
		dispatchOpenAI := func(actx context.Context, d router.Decision, p dispatch.Upstream, surface openAISurface, stripPromptCacheKey bool) error {
			resetResponsesAttempt(deps.responseWriter)
			prep, prepErr := prepareOpenAIAttempt(actx, deps, targetOpts, d, surface, stripPromptCacheKey)
			if prepErr != nil {
				return prepErr
			}
			pipe, pipeErr := buildOpenAIAttemptPipeline(actx, deps, d, prep, surface, targetNotice)
			if pipeErr != nil {
				return pipeErr
			}
			if deps.preludeBuf != nil {
				deps.preludeBuf.Seal()
			}
			err := p.Proxy(actx, d, prep, pipe.proxyWriter, deps.request)
			return finalizeOpenAIAttempt(actx, deps, d, surface, pipe, err)
		}
		return func(actx context.Context, d router.Decision, p dispatch.Upstream) error {
			surface := deps.responseSwitch.surface(d.Provider, credentials.ServedOnCodexSubscription(actx))
			gatewayKey := gatewayResponsesKey(actx, d.Provider)
			stripPromptCacheKey := deps.svc.engine.GatewayCaps().RejectsPromptCacheKey(gatewayKey)
			err := dispatchOpenAI(actx, d, p, surface, stripPromptCacheKey)
			if err != nil && !stripPromptCacheKey && gatewayKey != "" && !committed(deps.preludeBuf) &&
				providers.IsUpstreamPromptCacheKeyRejection(err) {
				deps.svc.engine.GatewayCaps().RememberRejectsPromptCacheKey(gatewayKey)
				stripPromptCacheKey = true
				deps.log.Warn("Gateway rejected prompt_cache_key; retrying without the affinity hint",
					"model", d.Model,
					"decision_provider", d.Provider)
				if deps.preludeBuf != nil {
					deps.preludeBuf.Discard()
				}
				err = dispatchOpenAI(actx, d, p, surface, true)
			}
			if err == nil || surface == surfaceChat ||
				committed(deps.preludeBuf) || !providers.IsUpstreamResponsesUnsupported(err) ||
				credentials.CodexSubscriptionModelRejected(err) {
				return err
			}
			if deps.responseSwitch.fallbackToChat(surface) != nil {
				return err
			}
			deps.svc.engine.GatewayCaps().RememberLacksResponses(deps.responsesEndpointKey)
			deps.log.Warn("OpenAI endpoint rejected the Responses API; retrying on chat/completions",
				"model", d.Model,
				"decision_provider", d.Provider)
			if deps.preludeBuf != nil {
				deps.preludeBuf.Discard()
			}
			return dispatchOpenAI(actx, d, p, surfaceChat, stripPromptCacheKey)
		}, nil
	case providers.FamilyGemini:
		*deps.crossFormat = true
		prep, emitErr := deps.env.PrepareGemini(deps.request.Header, targetOpts)
		if emitErr != nil {
			deps.log.Error("Failed to translate OpenAI request to Gemini format", "err", emitErr)
			return nil, fmt.Errorf("translate openai request to gemini: %w", emitErr)
		}
		dispatchGemini := func(actx context.Context, d router.Decision, p dispatch.Upstream, pr providers.PreparedRequest) (func(error) error, error) {
			resetResponsesAttempt(deps.responseWriter)
			var usage translate.UsageSink
			if deps.svc.usageRequired() {
				*deps.extractor = telemetry.NewUsageExtractor(d.Provider)
				usage = *deps.extractor
			}
			attemptSink, noticeErr := deps.makeMarkerSink(attemptNotice(actx, deps.request.Header, targetNotice))
			if noticeErr != nil {
				return func(err error) error { return err }, noticeErr
			}
			translator := translate.NewGeminiToOpenAISSETranslator(attemptSink, d.Model, usage)
			if deps.isResponses {
				deps.responsesWriter.SetUsageSource(translator.UsageFacts)
			}
			if deps.preludeBuf != nil {
				deps.preludeBuf.Seal()
			}
			rawErr := p.Proxy(actx, d, pr, translator, deps.request)
			finalize := func(err error) error {
				if err != nil && deps.env.Stream() && deps.preludeBuf.Committed() {
					_ = emitOpenAISSEErrorEvent(deps.sink, attributeStreamError(actx, d.Provider, err))
				}
				return finalizeAfterProxy(err, translator.Finalize)
			}
			return finalize, rawErr
		}
		return func(actx context.Context, d router.Decision, p dispatch.Upstream) error {
			retry := dispatch.GeminiToolModeAttempt{Log: deps.log, Buffer: deps.preludeBuf, Env: deps.env, Headers: deps.request.Header, Opts: targetOpts}
			return retry.Dispatch(prep, func(prepared providers.PreparedRequest) (func(error) error, error) {
				return dispatchGemini(actx, d, p, prepared)
			})
		}, nil
	case providers.FamilyAnthropic:
		*deps.crossFormat = true
		prep, emitErr := deps.env.PrepareAnthropic(deps.request.Header, targetOpts)
		if emitErr != nil {
			deps.log.Error("Failed to translate OpenAI request to Anthropic format", "err", emitErr)
			return nil, fmt.Errorf("translate openai request: %w", emitErr)
		}
		dispatchAnthropic := func(actx context.Context, d router.Decision, p dispatch.Upstream, attemptPrep providers.PreparedRequest, fast bool) (func(error) error, error) {
			resetResponsesAttempt(deps.responseWriter)
			*deps.fastServed = fast
			var usage translate.UsageSink
			if deps.svc.usageRequired() {
				*deps.extractor = telemetry.NewUsageExtractor(providers.ProviderAnthropic)
				(*deps.extractor).SetRequestCacheTTL1h(func() bool { return translate.AnthropicRequestCacheTTL1h(attemptPrep.Body) })
				usage = *deps.extractor
			}
			attemptSink, noticeErr := deps.makeMarkerSink(attemptNotice(actx, deps.request.Header, targetNotice))
			if noticeErr != nil {
				return func(err error) error { return err }, noticeErr
			}
			translator := translate.NewSSETranslator(attemptSink, d.Model, usage)
			if deps.isResponses {
				deps.responsesWriter.SetUsageSource(translator.UsageFacts)
			}
			if deps.preludeBuf != nil {
				deps.preludeBuf.Seal()
			}
			toolNames := translate.NewAnthropicToolNameWriter(translator, attemptPrep.ResponseToolNames)
			rawErr := p.Proxy(actx, d, attemptPrep, toolNames, deps.request)
			finalize := func(err error) error {
				if err != nil && deps.env.Stream() && deps.preludeBuf.Committed() {
					_ = emitOpenAISSEErrorEvent(deps.sink, attributeStreamError(actx, d.Provider, err))
				}
				err = finalizeAfterProxy(finalizeAfterProxy(err, toolNames.Finalize), translator.Finalize)
				*deps.respSummary = translator.Summary()
				*deps.nativeRespSummary = false
				return err
			}
			return finalize, rawErr
		}
		return func(actx context.Context, d router.Decision, p dispatch.Upstream) error {
			attemptOpts := targetOpts
			attemptOpts.TargetProvider = d.Provider
			attemptOpts.FastMode = fastModeForAttempt(actx, d.Model, d.Provider)
			attemptPrep := prep
			if attemptOpts.FastMode != targetOpts.FastMode {
				var emitErr error
				attemptPrep, emitErr = deps.env.PrepareAnthropic(deps.request.Header, attemptOpts)
				if emitErr != nil {
					deps.log.Error("Failed to re-translate OpenAI request to Anthropic format for fast-tier change", "err", emitErr)
					return fmt.Errorf("translate openai request: %w", emitErr)
				}
			}
			finalize, rawErr := dispatchAnthropic(actx, d, p, attemptPrep, attemptOpts.FastMode)
			rawErr, _ = retryAnthropicStandardSpeed(deps.log, deps.preludeBuf, d, attemptOpts, rawErr, func(standardOpts translate.EmitOptions) (func() error, error) {
				standardPrep, emitErr := deps.env.PrepareAnthropic(deps.request.Header, standardOpts)
				if emitErr != nil {
					return nil, emitErr
				}
				return func() error {
					var standardErr error
					finalize, standardErr = dispatchAnthropic(actx, d, p, standardPrep, false)
					return standardErr
				}, nil
			})
			return finalize(rawErr)
		}, nil
	default:
		return nil, fmt.Errorf("%w: %s (no translation path defined)", ErrProviderNotConfigured, target.Provider)
	}
}
