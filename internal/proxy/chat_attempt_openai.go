package proxy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/tidwall/sjson"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/translate"
	providerusage "weave-os/router/internal/usage"
)

type openAIAttemptPipeline struct {
	proxyWriter    http.ResponseWriter
	refusalGate    *cyberRefusalGate
	seedToolCalls  *translate.SeedToolCallChatWriter
	translator     *translate.ResponsesToOpenAIChatWriter
	toolNames      *translate.ToolNameWriter
	nativeTerminal *ingress.ResponsesTerminalObserver
	chatTerminal   *dispatch.StreamTerminalObserver
}

func prepareOpenAIAttempt(actx context.Context, deps chatAttemptDeps, targetOpts translate.EmitOptions, d router.Decision, surface openAISurface, stripPromptCacheKey bool) (providers.PreparedRequest, error) {
	if surface == surfaceResponsesNative {
		return prepareCodexNativeAttempt(actx, deps, targetOpts, d)
	}
	attemptOpts := targetOpts
	attemptOpts.TargetProvider = d.Provider
	attemptOpts.StripPromptCacheKey = stripPromptCacheKey
	attemptOpts.FastMode = fastModeForAttempt(actx, d.Model, d.Provider)
	attemptOpts.ReasoningReplayScope = deps.svc.engine.ReasoningReplayScope(actx, d)
	*deps.fastServed = attemptOpts.FastMode
	var prep providers.PreparedRequest
	var emitErr error
	if surface == surfaceResponsesTranslated {
		prep, emitErr = deps.env.PrepareOpenAIResponses(deps.request.Header, attemptOpts)
	} else {
		prep, emitErr = routingpolicy.PrepareOpenAIForTurn(deps.env, deps.request.Header, attemptOpts, deps.routeRes.TurnType)
	}
	if emitErr != nil {
		deps.log.Error("Failed to emit OpenAI body", "err", emitErr,
			"decision_provider", d.Provider, "endpoint", prep.Endpoint)
		return providers.PreparedRequest{}, fmt.Errorf("emit body: %w", emitErr)
	}
	return prep, nil
}

func prepareCodexNativeAttempt(actx context.Context, deps chatAttemptDeps, targetOpts translate.EmitOptions, d router.Decision) (providers.PreparedRequest, error) {
	outBody, setErr := sjson.SetBytes(deps.responsesBody, "model", d.Model)
	if setErr != nil {
		deps.log.Error("Failed to set routed model on Codex Responses body", "err", setErr, "decision_model", d.Model)
		return providers.PreparedRequest{}, fmt.Errorf("set codex model: %w", setErr)
	}
	outBody, setErr = translate.ClampResponsesInputCallIDs(outBody)
	if setErr != nil {
		return providers.PreparedRequest{}, fmt.Errorf("clamp codex call_id: %w", setErr)
	}
	nativeOpts := targetOpts
	nativeOpts.TargetProvider = d.Provider
	nativeOpts.FastMode = fastModeForAttempt(actx, d.Model, d.Provider)
	*deps.fastServed = nativeOpts.FastMode
	outBody, setErr = routingpolicy.CodexNativeFastMode(outBody, nativeOpts, deps.routeRes.TurnType)
	if setErr != nil {
		return providers.PreparedRequest{}, fmt.Errorf("set codex service_tier: %w", setErr)
	}
	outBody, setErr = routingpolicy.CodexNativeEffort(outBody, nativeOpts, deps.routeRes.TurnType)
	if setErr != nil {
		return providers.PreparedRequest{}, fmt.Errorf("set codex reasoning effort: %w", setErr)
	}
	return providers.PreparedRequest{
		Body:     outBody,
		Endpoint: providers.EndpointResponses,
		Headers:  make(http.Header),
		Stats: providers.RequestMutationStats{
			Transformations: responseTransformationsFromContext(actx),
		},
	}, nil
}

func buildOpenAIAttemptPipeline(actx context.Context, deps chatAttemptDeps, d router.Decision, prep providers.PreparedRequest, surface openAISurface, targetNotice translate.RouterNotice) (*openAIAttemptPipeline, error) {
	noticeSink, noticeErr := deps.makeMarkerSink(attemptNotice(actx, deps.request.Header, targetNotice))
	if noticeErr != nil {
		return nil, fmt.Errorf("emit OpenAI router notice: %w", noticeErr)
	}
	refusalGate := newCyberRefusalGate(noticeSink,
		*deps.cyberRetryArmed && d.Provider == providers.ProviderOpenAI)
	if surface == surfaceResponsesNative && deps.env.Stream() && *deps.preOutputRescueArmed {
		refusalGate.holdPreOutputFailure()
	}
	pipe := &openAIAttemptPipeline{refusalGate: refusalGate}
	var attemptSink http.ResponseWriter = refusalGate
	if surface == surfaceChat {
		if names := deps.env.SeedToolCallNames(prep.ResponseToolNames); len(names) > 0 {
			pipe.seedToolCalls = translate.NewSeedToolCallChatWriter(attemptSink, names)
			attemptSink = pipe.seedToolCalls
		}
	}
	pipe.proxyWriter = attemptSink
	wireOpenAIAttemptSurface(deps, d, prep, surface, attemptSink, pipe)
	if surface == surfaceChat && deps.isResponses {
		deps.responsesWriter.SetUsageSource((*deps.extractor).UsageFacts)
	}
	if surface == surfaceChat && !deps.isResponses && deps.env.Stream() {
		pipe.chatTerminal = dispatch.NewStreamTerminalObserver(pipe.proxyWriter, dispatch.NativeStreamOpenAIChat)
		pipe.proxyWriter = pipe.chatTerminal
	}
	return pipe, nil
}

func wireOpenAIAttemptSurface(deps chatAttemptDeps, d router.Decision, prep providers.PreparedRequest, surface openAISurface, attemptSink http.ResponseWriter, pipe *openAIAttemptPipeline) {
	switch {
	case surface == surfaceResponsesTranslated:
		var usage translate.UsageSink
		if deps.svc.usageRequired() {
			*deps.extractor = telemetry.NewUsageExtractor(d.Provider)
			usage = *deps.extractor
		}
		pipe.translator = translate.NewResponsesToOpenAIChatWriter(attemptSink, d.Model, usage).
			WithLogger(deps.log).
			WithToolValidator(deps.toolValidator)
		if providers.OutputExcludesReasoning(d.Provider) {
			pipe.translator.SetUsageOutputBasis(providerusage.OutputExcludesReasoning)
		}
		if deps.isResponses {
			deps.responsesWriter.SetUsageSource(pipe.translator.UsageFacts)
		}
		if err := pipe.translator.Prelude(deps.env.Stream()); err != nil {
			deps.log.Error("chat/completions prelude failed (Responses upstream)", "err", err)
		}
		pipe.toolNames = translate.NewOpenAIToolNameWriter(pipe.translator, prep.ResponseToolNames)
		pipe.proxyWriter = pipe.toolNames
	case surface == surfaceResponsesNative:
		pipe.nativeTerminal = ingress.NewResponsesTerminalObserver(attemptSink)
		pipe.proxyWriter = pipe.nativeTerminal
		if deps.svc.usageRequired() {
			*deps.extractor, pipe.proxyWriter = deps.svc.turnTelemetry.newUsageExtractor(pipe.nativeTerminal, d.Provider)
		}
	case deps.svc.usageRequired() || deps.isResponses:
		*deps.extractor, pipe.proxyWriter = deps.svc.turnTelemetry.newUsageExtractor(attemptSink, d.Provider)
	}
}

func finalizeOpenAIAttempt(actx context.Context, deps chatAttemptDeps, d router.Decision, surface openAISurface, pipe *openAIAttemptPipeline, err error) error {
	if pipe.nativeTerminal != nil && pipe.nativeTerminal.Observed() && errors.Is(err, context.Canceled) {
		err = nil
	}
	err = finalizeChatAttemptStream(err, pipe.chatTerminal, pipe.seedToolCalls, deps.log, d)
	if err != nil && surface != surfaceResponsesNative && deps.env.Stream() && deps.preludeBuf.Committed() {
		_ = emitOpenAISSEErrorEvent(deps.sink, attributeStreamError(actx, d.Provider, err))
	}
	if pipe.translator != nil {
		err = finalizeAfterProxy(finalizeAfterProxy(err, pipe.toolNames.Finalize), pipe.translator.Finalize)
		if err == nil {
			err = pipe.translator.UpstreamError()
		}
		*deps.respSummary = pipe.translator.Summary()
		*deps.nativeRespSummary = false
	} else if pipe.nativeTerminal != nil {
		err = finalizeNativeResponsesTerminal(actx, deps, pipe, err)
	}
	return finalizeCyberRefusal(deps, d, pipe.refusalGate, err)
}

func finalizeNativeResponsesTerminal(actx context.Context, deps chatAttemptDeps, pipe *openAIAttemptPipeline, err error) error {
	pipe.nativeTerminal.Finalize()
	if rw, ok := deps.responseWriter.(*translate.ResponsesWriter); ok {
		err = finalizeAfterProxy(err, rw.Finalize)
	}
	if err == nil && deps.env.Stream() {
		err = pipe.nativeTerminal.Err()
	}
	if dispatch.IsStreamTerminalMissing(err) {
		pipe.refusalGate.Abandon()
	}
	if pipe.nativeTerminal.Observed() && pipe.nativeTerminal.Signals().OutputLimitReached {
		(*deps.extractor).RecordOutputLimitReached()
	}
	*deps.respSummary = translate.ResponseSummary{UpstreamFinishReason: pipe.nativeTerminal.Signals().FinishReason}
	*deps.nativeRespSummary = false
	if pipe.nativeTerminal.Observed() && deps.svc.turnTelemetry.flags.resolveNativeOpenAIResponseSignals(actx) {
		deps.respSummary.StopReason = pipe.nativeTerminal.Signals().FinishReason
		deps.respSummary.ToolUseBlocks = pipe.nativeTerminal.Signals().ToolCalls
		*deps.nativeRespSummary = true
	}
	return err
}

func finalizeCyberRefusal(deps chatAttemptDeps, d router.Decision, refusalGate *cyberRefusalGate, err error) error {
	if releaseErr := refusalGate.finalizeAttempt(err); releaseErr != nil && (err == nil || providers.IsUpstreamCyberPolicyRefusal(releaseErr)) {
		err = releaseErr
	}
	if err != nil && refusalGate.holdFailure && refusalGate.releaseEvent != "" {
		deps.log.Warn("Held Responses stream released before upstream failure",
			"model", d.Model,
			"provider", d.Provider,
			"release_event", refusalGate.releaseEvent,
			"release_item_type", refusalGate.releaseItemType,
			"err", err)
	}
	if refusalGate.refused {
		*deps.cyberRefusalSeen = true
	}
	if refusalGate.withheld {
		err = providers.CyberPolicyRefusalError()
	}
	return err
}

func finalizeChatAttemptStream(err error, chatTerminal *dispatch.StreamTerminalObserver, seedToolCalls *translate.SeedToolCallChatWriter, log *slog.Logger, d router.Decision) error {
	if chatTerminal != nil {
		flushErr := chatTerminal.FlushPending()
		if err == nil {
			err = flushErr
		}
	}
	if seedToolCalls != nil {
		finErr := seedToolCalls.Finalize()
		if err == nil {
			err = finErr
		}
		if n := seedToolCalls.ConvertedToolCalls(); n > 0 {
			log.Warn("Recovered tool calls from Seed text markup",
				"model", d.Model,
				"provider", d.Provider,
				"tool_calls", n)
		}
	}
	if err == nil && chatTerminal != nil {
		err = chatTerminal.StreamErr()
	}
	return err
}
