package translate_test

import (
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const deepSeekFlash = "deepseek/deepseek-v4.1-flash"

func TestDeepSeekThinkingFlags(t *testing.T) {
	const chat = `{"model":"source","max_tokens":64,"messages":[{"role":"user","content":"Hi"}]`
	const gemini = `{"model":"source","contents":[{"role":"user","parts":[{"text":"Hi"}]}]`
	cases := []struct {
		name  string
		parse func([]byte) (*translate.RequestEnvelope, error)
		body  string
		force string
		want  string
	}{
		{"openai absent", translate.ParseOpenAI, chat + `}`, "", "false"},
		{"openai none", translate.ParseOpenAI, chat + `,"reasoning_effort":"none"}`, "", "false"},
		{"openai disabled", translate.ParseOpenAI, chat + `,"reasoning":{"enabled":false}}`, "", "false"},
		{"openai high", translate.ParseOpenAI, chat + `,"reasoning_effort":"high"}`, "", ""},
		{"openai enabled", translate.ParseOpenAI, chat + `,"reasoning":{"enabled":true}}`, "", ""},
		{"anthropic absent", translate.ParseAnthropic, chat + `}`, "", "false"},
		{"anthropic disabled", translate.ParseAnthropic, chat + `,"thinking":{"type":"disabled"}}`, "", "false"},
		{"anthropic enabled", translate.ParseAnthropic, chat + `,"thinking":{"type":"enabled","budget_tokens":1024}}`, "", ""},
		{"anthropic adaptive", translate.ParseAnthropic, chat + `,"thinking":{"type":"adaptive"}}`, "", ""},
		{"gemini absent", translate.ParseGemini, gemini + `}`, "", "false"},
		{"gemini zero budget", translate.ParseGemini, gemini + `,"generationConfig":{"thinkingConfig":{"thinkingBudget":0}}}`, "", "false"},
		{"gemini budget", translate.ParseGemini, gemini + `,"generationConfig":{"thinkingConfig":{"thinkingBudget":1024}}}`, "", ""},
		{"gemini dynamic budget", translate.ParseGemini, gemini + `,"generationConfig":{"thinkingConfig":{"thinkingBudget":-1}}}`, "", ""},
		{"forced effort", translate.ParseOpenAI, chat + `,"reasoning_effort":"none"}`, "high", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, err := tc.parse([]byte(tc.body))
			require.NoError(t, err)
			prep, err := env.PrepareOpenAI(nil, translate.EmitOptions{
				TargetModel:    deepSeekFlash,
				TargetProvider: providers.ProviderMakora,
				Capabilities:   router.Lookup(deepSeekFlash),
				ForceEffort:    tc.force,
			})
			require.NoError(t, err)
			assert.Equal(t, tc.want, gjson.GetBytes(prep.Body, "chat_template_kwargs.thinking").Raw)
		})
	}
}

func TestDeepSeekThinkingFlagsDoNotUseVerbatimWhenFlagNeeded(t *testing.T) {
	env, err := translate.ParseOpenAI([]byte(`{"model":"deepseek/deepseek-v4.1-flash","messages":[]}`))
	require.NoError(t, err)
	_, verbatim := env.PrepareOpenAIVerbatim(translate.EmitOptions{
		TargetModel: deepSeekFlash, TargetProvider: providers.ProviderMakora, Capabilities: router.Lookup(deepSeekFlash),
	})
	assert.False(t, verbatim)
}

func TestDeepSeekThinkingFlagsMergeTemplateKwargs(t *testing.T) {
	for _, source := range []struct {
		name  string
		parse func([]byte) (*translate.RequestEnvelope, error)
		body  string
	}{
		{"openai", translate.ParseOpenAI, `{"model":"source","messages":[]`},
		{"anthropic", translate.ParseAnthropic, `{"model":"source","max_tokens":64,"messages":[{"role":"user","content":"Hi"}]`},
		{"gemini", translate.ParseGemini, `{"model":"source","contents":[{"role":"user","parts":[{"text":"Hi"}]}]`},
	} {
		t.Run(source.name, func(t *testing.T) {
			for _, tc := range []struct{ input, want string }{
				{`{"custom":"kept"}`, `{"custom":"kept","thinking":false}`},
				{`{"custom":"kept","thinking":true}`, `{"custom":"kept","thinking":true}`},
			} {
				env, err := source.parse([]byte(source.body + `,"chat_template_kwargs":` + tc.input + `}`))
				require.NoError(t, err)
				prep, err := env.PrepareOpenAI(nil, translate.EmitOptions{
					TargetModel: deepSeekFlash, TargetProvider: providers.ProviderMakora, Capabilities: router.Lookup(deepSeekFlash),
				})
				require.NoError(t, err)
				assert.JSONEq(t, tc.want, gjson.GetBytes(prep.Body, "chat_template_kwargs").Raw)
			}
		})
	}
}

func TestDeepSeekThinkingFlagsLeaveOtherProvidersUnchanged(t *testing.T) {
	env, err := translate.ParseOpenAI([]byte(`{"model":"source","messages":[]}`))
	require.NoError(t, err)
	for _, provider := range []string{providers.ProviderOpenRouter, "", providers.ProviderFireworks} {
		prep, err := env.PrepareOpenAI(nil, translate.EmitOptions{
			TargetModel: deepSeekFlash, TargetProvider: provider, Capabilities: router.Lookup(deepSeekFlash),
		})
		require.NoError(t, err)
		assert.False(t, gjson.GetBytes(prep.Body, "chat_template_kwargs").Exists(), provider)
	}
}
