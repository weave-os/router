package translate_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/translate"
)

// A JSON null effort field is only meaningful on the Gemini thinkingLevel
// branch, where it means "thinking off". On the shared effort fields it must
// stay absent so an explicit null cannot override an adaptive-thinking model's
// auto intent, or force an unrelated format to disabled.
func TestParseReasoningIntent_NullEffortIsScopedToGeminiThinkingLevel(t *testing.T) {
	cases := []struct {
		name   string
		format translate.Format
		body   string
		want   translate.ReasoningIntentKind
	}{
		{"anthropic adaptive with null effort stays auto", translate.FormatAnthropic, `{"thinking":{"type":"adaptive"},"output_config":{"effort":null}}`, translate.ReasoningAuto},
		{"anthropic null effort alone is absent", translate.FormatAnthropic, `{"output_config":{"effort":null}}`, ""},
		{"anthropic adaptive without effort stays auto", translate.FormatAnthropic, `{"thinking":{"type":"adaptive"}}`, translate.ReasoningAuto},
		{"anthropic null reasoning_effort is absent", translate.FormatAnthropic, `{"reasoning_effort":null}`, ""},
		{"openai null reasoning_effort is absent", translate.FormatOpenAI, `{"reasoning_effort":null}`, ""},
		{"openai responses null reasoning.effort is absent", translate.FormatOpenAIResponses, `{"reasoning":{"effort":null}}`, ""},
		{"gemini null thinkingLevel is disabled", translate.FormatGemini, `{"generationConfig":{"thinkingConfig":{"thinkingLevel":null}}}`, translate.ReasoningDisabled},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, translate.ParseReasoningIntent(tc.format, []byte(tc.body)).Kind, tc.name)
	}
}

func TestParseReasoningIntent_GeminiThinkingLevelTrimsWhitespace(t *testing.T) {
	for _, level := range []string{`"disabled"`, `" disabled "`, `" DISABLED "`, `"none"`} {
		body := `{"generationConfig":{"thinkingConfig":{"thinkingLevel":` + level + `}}}`
		assert.Equal(t, translate.ReasoningDisabled, translate.ParseReasoningIntent(translate.FormatGemini, []byte(body)).Kind, level)
	}
	body := `{"generationConfig":{"thinkingConfig":{"thinkingLevel":"  HIGH  "}}}`
	assert.Equal(t, "high", translate.ParseReasoningIntent(translate.FormatGemini, []byte(body)).Level)
}
