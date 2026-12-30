package proxy

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/timing"
	"weave-os/router/internal/translate"
	providerusage "weave-os/router/internal/usage"
)

type geminiAttempt struct {
	env           *translate.RequestEnvelope
	r             *http.Request
	opts          translate.EmitOptions
	nativePrep    providers.PreparedRequest
	decision      router.Decision
	upstream      dispatch.Upstream
	sink          http.ResponseWriter
	prelude       *preludeBuffer
	telemetry     turnTelemetry
	usageRequired bool
	extractor     **telemetry.UsageExtractor
	log           *slog.Logger
}

func proxyGeminiAttempt(ctx context.Context, a geminiAttempt) error {
	translation := timing.PathFrom(ctx).Start(timing.Translation)
	target, err := geminiAttemptTargetFor(a.env, a.r.Header, a.opts, a.nativePrep, a.decision, a.sink)
	translation.End()
	if err != nil {
		a.log.Error("Failed to translate Gemini request for the target provider", "err", err, "decision_provider", a.decision.Provider)
		return err
	}
	proxySink := target.upstream
	if a.usageRequired {
		*a.extractor, proxySink = a.telemetry.newUsageExtractor(target.upstream, a.decision.Provider)
	}
	a.prelude.Seal()
	return finalizeAfterProxy(a.upstream.Proxy(ctx, a.decision, target.prep, proxySink, a.r), target.finalize)
}

type geminiAttemptTarget struct {
	prep     providers.PreparedRequest
	upstream http.ResponseWriter
	finalize func() error
}

func geminiAttemptTargetFor(env *translate.RequestEnvelope, headers http.Header, opts translate.EmitOptions, nativePrep providers.PreparedRequest, d router.Decision, sink http.ResponseWriter) (geminiAttemptTarget, error) {
	opts.TargetProvider = d.Provider
	switch providers.FamilyFor(d.Provider) {
	case providers.FamilyGemini:
		return geminiAttemptTarget{prep: nativePrep, upstream: sink, finalize: func() error { return nil }}, nil
	case providers.FamilyAnthropic:
		prep, err := env.PrepareAnthropic(withoutAnthropicClientHeaders(headers), opts)
		if err != nil {
			return geminiAttemptTarget{}, fmt.Errorf("translate gemini request to anthropic: %w", err)
		}
		toGemini := translate.NewOpenAIChatToGeminiWriter(sink, d.Model)
		chat := translate.NewSSETranslator(toGemini, d.Model, nil)
		toolNameWriter := translate.NewAnthropicToolNameWriter(chat, prep.ResponseToolNames)
		return geminiAttemptTarget{prep: prep, upstream: toolNameWriter, finalize: func() error {
			return finalizeAfterProxy(finalizeAfterProxy(toolNameWriter.Finalize(), chat.Finalize), toGemini.Finalize)
		}}, nil
	case providers.FamilyOpenAICompat:
		if geminiTurnNeedsOpenAIResponses(env, opts, d) {
			return geminiOpenAIResponsesTarget(env, headers, opts, d, sink)
		}
		prep, err := env.PrepareOpenAI(headers, opts)
		if err != nil {
			return geminiAttemptTarget{}, fmt.Errorf("translate gemini request to openai: %w", err)
		}
		toGemini := translate.NewOpenAIChatToGeminiWriter(sink, d.Model)
		if providers.OutputExcludesReasoning(d.Provider) {
			toGemini.SetUsageOutputBasis(providerusage.OutputExcludesReasoning)
		}
		toolNameWriter := translate.NewOpenAIToolNameWriter(toGemini, prep.ResponseToolNames)
		return geminiAttemptTarget{prep: prep, upstream: toolNameWriter, finalize: func() error {
			return finalizeAfterProxy(toolNameWriter.Finalize(), toGemini.Finalize)
		}}, nil
	default:
		return geminiAttemptTarget{}, fmt.Errorf("%w: provider %q", ingress.ErrGeminiCrossFormatUnsupported, d.Provider)
	}
}

func geminiTurnNeedsOpenAIResponses(env *translate.RequestEnvelope, opts translate.EmitOptions, d router.Decision) bool {
	return d.Provider == providers.ProviderOpenAI && translate.UseOpenAIResponsesAPI(translate.ResponsesRoute{
		Provider:       d.Provider,
		Capabilities:   opts.Capabilities,
		HasTools:       env.HasTools(),
		ChatOnlyParams: env.RequiresChatCompletionsParams(opts.Capabilities),
	})
}

func geminiOpenAIResponsesTarget(env *translate.RequestEnvelope, headers http.Header, opts translate.EmitOptions, d router.Decision, sink http.ResponseWriter) (geminiAttemptTarget, error) {
	prep, err := env.PrepareOpenAIResponsesFromGemini(headers, opts)
	if err != nil {
		return geminiAttemptTarget{}, fmt.Errorf("translate gemini request to openai responses: %w", err)
	}
	toGemini := translate.NewOpenAIChatToGeminiWriter(sink, d.Model)
	chat := translate.NewResponsesToOpenAIChatWriter(toGemini, d.Model, nil)
	if err := chat.Prelude(env.Stream()); err != nil {
		return geminiAttemptTarget{}, fmt.Errorf("start openai responses translation: %w", err)
	}
	toolNameWriter := translate.NewOpenAIToolNameWriter(chat, prep.ResponseToolNames)
	return geminiAttemptTarget{prep: prep, upstream: toolNameWriter, finalize: func() error {
		return finalizeAfterProxy(finalizeAfterProxy(toolNameWriter.Finalize(), chat.Finalize), toGemini.Finalize)
	}}, nil
}

func withoutAnthropicClientHeaders(headers http.Header) http.Header {
	stripped := headers.Clone()
	stripped.Del("anthropic-beta")
	stripped.Del("anthropic-version")
	return stripped
}
