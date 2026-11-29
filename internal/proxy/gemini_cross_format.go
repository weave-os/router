package proxy

import (
	"fmt"
	"net/http"

	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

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
		prep, err := env.PrepareAnthropic(headers, opts)
		if err != nil {
			return geminiAttemptTarget{}, fmt.Errorf("translate gemini request to anthropic: %w", err)
		}
		toGemini := translate.NewOpenAIChatToGeminiWriter(sink, d.Model)
		chat := translate.NewSSETranslator(toGemini, d.Model, nil)
		toolNames := translate.NewAnthropicToolNameWriter(chat, prep.ResponseToolNames)
		return geminiAttemptTarget{prep: prep, upstream: toolNames, finalize: func() error {
			return finalizeAfterProxy(finalizeAfterProxy(toolNames.Finalize(), chat.Finalize), toGemini.Finalize)
		}}, nil
	case providers.FamilyOpenAICompat:
		prep, err := env.PrepareOpenAI(headers, opts)
		if err != nil {
			return geminiAttemptTarget{}, fmt.Errorf("translate gemini request to openai: %w", err)
		}
		toGemini := translate.NewOpenAIChatToGeminiWriter(sink, d.Model)
		toolNames := translate.NewOpenAIToolNameWriter(toGemini, prep.ResponseToolNames)
		return geminiAttemptTarget{prep: prep, upstream: toolNames, finalize: func() error {
			return finalizeAfterProxy(toolNames.Finalize(), toGemini.Finalize)
		}}, nil
	default:
		return geminiAttemptTarget{}, fmt.Errorf("%w: provider %q", ingress.ErrGeminiCrossFormatUnsupported, d.Provider)
	}
}
