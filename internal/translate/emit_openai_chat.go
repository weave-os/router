package translate

import (
	"fmt"
	"net/http"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/catalog"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func (e *RequestEnvelope) PrepareOpenAI(_ http.Header, opts EmitOptions) (providers.PreparedRequest, error) {
	source := e
	requested := thinkingTemplateKwargRequested(e, opts)
	if e.format == FormatGemini {
		chat, err := e.openAIChatEnvelopeFromGemini()
		if err != nil {
			return providers.PreparedRequest{}, err
		}
		e = chat
	}
	e, err := e.withRouterSystemAppends(opts)
	if err != nil {
		return providers.PreparedRequest{}, err
	}
	e, err = e.withUnambiguousReadPrefixes()
	if err != nil {
		return providers.PreparedRequest{}, err
	}
	var body []byte
	var stats providers.RequestMutationStats
	var toolNames map[string]string
	switch e.format {
	case FormatOpenAI:
		body, err = e.buildOpenAIFromOpenAI(opts)
	case FormatAnthropic:
		body, stats, err = e.buildOpenAIFromAnthropic(opts)
		toolNames = openAIToolNameAliases(e.body, anthropicRequestToolNamePaths)
	default:
		return providers.PreparedRequest{}, fmt.Errorf("unsupported source format for OpenAI emit: %d", e.format)
	}
	if err != nil {
		return providers.PreparedRequest{}, err
	}
	body, err = ensureOpenAIToolParameters(body)
	if err != nil {
		return providers.PreparedRequest{}, err
	}
	if toolTurnNeedsExplicitEffortNone(opts, hasNonEmptyTools(body)) {
		body, err = sjson.SetBytes(body, "reasoning_effort", "none")
		if err != nil {
			return providers.PreparedRequest{}, fmt.Errorf("set reasoning_effort none: %w", err)
		}
	}
	headers := make(http.Header)
	body, err = applySessionAffinity(body, headers, opts)
	if err != nil {
		return providers.PreparedRequest{}, err
	}
	body, err = ApplyOpenAIFastMode(body, opts)
	if err != nil {
		return providers.PreparedRequest{}, err
	}
	body, err = applyThinkingTemplateKwargIfNeeded(body, source, opts, requested)
	if err != nil {
		return providers.PreparedRequest{}, err
	}
	return providers.PreparedRequest{Body: body, Headers: headers, Stats: stats, ResponseToolNames: toolNames}, nil
}

func acceptsThinkingTemplateKwarg(opts EmitOptions) bool {
	return catalog.AcceptsThinkingTemplateKwarg(opts.TargetModel, opts.TargetProvider)
}

func thinkingTemplateKwargRequested(env *RequestEnvelope, opts EmitOptions) bool {
	if !acceptsThinkingTemplateKwarg(opts) {
		return false
	}
	if resolveReasoningEffortFor(opts) != "" {
		return true
	}
	if env.format == FormatAnthropic {
		switch gjson.GetBytes(env.body, "thinking.type").String() {
		case "enabled":
			return true
		case "adaptive":
			return env.ReasoningIntent().Kind != ReasoningDisabled
		default:
			return false
		}
	}
	intent := env.ReasoningIntent()
	if intent.Kind != "" {
		return intent.Kind != ReasoningDisabled
	}
	return env.format == FormatOpenAI && gjson.GetBytes(env.body, "reasoning.enabled").Type == gjson.True
}

func needsThinkingTemplateKwarg(body []byte, opts EmitOptions, requested bool) bool {
	return !requested && acceptsThinkingTemplateKwarg(opts) && !gjson.GetBytes(body, "chat_template_kwargs.thinking").Exists()
}

func applyThinkingTemplateKwargIfNeeded(body []byte, source *RequestEnvelope, opts EmitOptions, requested bool) ([]byte, error) {
	if !acceptsThinkingTemplateKwarg(opts) {
		return body, nil
	}
	if source.format != FormatOpenAI {
		if kwargs := gjson.GetBytes(source.body, "chat_template_kwargs"); kwargs.IsObject() {
			out, err := sjson.SetRawBytes(body, "chat_template_kwargs", []byte(kwargs.Raw))
			if err != nil {
				return nil, fmt.Errorf("preserve deepseek chat_template_kwargs: %w", err)
			}
			body = out
		}
	}
	if !needsThinkingTemplateKwarg(body, opts, requested) {
		return body, nil
	}
	out, err := sjson.SetBytes(body, "chat_template_kwargs.thinking", false)
	if err != nil {
		return nil, fmt.Errorf("set deepseek chat_template_kwargs.thinking: %w", err)
	}
	return out, nil
}
