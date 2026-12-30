package translate

import (
	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/router"
)

func writeAnthropicModelControls(jw *jsonWriter, body []byte, opts EmitOptions) {
	writeAnthropicSamplingParams(jw, body, opts.Capabilities)
	writeAnthropicEffort(jw, body, opts)
}

func writeAnthropicEffort(jw *jsonWriter, body []byte, opts EmitOptions) {
	level := anthropicEffortFromOpenAI(body, opts)
	if level == "" {
		return
	}
	jw.Key("output_config")
	jw.Obj()
	jw.Key("effort")
	jw.Str(level)
	jw.EndObj()
}

func anthropicEffortFromOpenAI(body []byte, opts EmitOptions) string {
	if !opts.Capabilities.Supports(router.CapAdaptiveThinking) {
		return ""
	}
	if forced := EffectiveReasoningEffort(opts); forced != "" {
		return forced
	}
	intent := ParseReasoningIntent(FormatOpenAI, body)
	if opts.ClientEffort != "" {
		intent = parseReasoningEffort(jsonpath.Result{Type: jsonpath.String, Str: opts.ClientEffort}, "openai.responses.reasoning.effort")
	}
	applied, err := ApplyReasoningIntent(intent, opts.Capabilities, "")
	if err != nil || applied.Kind != ReasoningLevel {
		return ""
	}
	return applied.Level
}
