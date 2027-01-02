package translate_test

import (
	"net/http"
	"testing"

	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const forcedToolTools = `[{"name":"lookup","description":"Look up the number stored under a key.","input_schema":{"type":"object","properties":{"key":{"type":"string"}},"required":["key"]}},{"name":"ping","description":"Check that the service is up.","input_schema":{"type":"object","properties":{}}}]`

func prepareAnthropicForModel(t *testing.T, body []byte, model string) []byte {
	t.Helper()
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: model, Capabilities: router.Lookup(model)})
	require.NoError(t, err)
	return prep.Body
}

func prepareOpenAIToAnthropicForModel(t *testing.T, body []byte, model string) []byte {
	t.Helper()
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: model, Capabilities: router.Lookup(model)})
	require.NoError(t, err)
	return prep.Body
}

func lastSystemText(body []byte) string {
	system := gjson.GetBytes(body, "system")
	if system.Type == gjson.String {
		return system.String()
	}
	blocks := system.Array()
	if len(blocks) == 0 {
		return ""
	}
	return blocks[len(blocks)-1].Get("text").String()
}

func TestForcedNamedToolChoiceKeepsIntentOnAutoOnlyModels(t *testing.T) {
	for _, model := range []string{"claude-sonnet-5-5", "claude-opus-5-5", "claude-fable-5-2"} {
		t.Run(model, func(t *testing.T) {
			body := []byte(`{"model":"` + model + `","max_tokens":1200,"system":"You are terse.","tools":` + forcedToolTools + `,"tool_choice":{"type":"tool","name":"ping"},"messages":[{"role":"user","content":"Say hello."}]}`)
			out := prepareAnthropicForModel(t, body, model)

			assert.Equal(t, "auto", gjson.GetBytes(out, "tool_choice.type").String())
			assert.False(t, gjson.GetBytes(out, "tool_choice.name").Exists())
			assert.True(t, gjson.GetBytes(out, "tool_choice.disable_parallel_tool_use").Bool(), "a named forced tool allows exactly one call")
			system := lastSystemText(out)
			assert.Contains(t, system, "You are terse.")
			assert.Contains(t, system, "`ping`", "the downgraded request must still tell the model which tool to call")
		})
	}
}

func TestForcedAnyToolChoiceKeepsIntentOnAutoOnlyModels(t *testing.T) {
	body := []byte(`{"model":"claude-sonnet-5-5","max_tokens":1200,"system":[{"type":"text","text":"You are terse.","cache_control":{"type":"ephemeral"}}],"tools":` + forcedToolTools + `,"tool_choice":{"type":"any"},"messages":[{"role":"user","content":"Say hello."}]}`)
	out := prepareAnthropicForModel(t, body, "claude-sonnet-5-5")

	assert.Equal(t, "auto", gjson.GetBytes(out, "tool_choice.type").String())
	assert.False(t, gjson.GetBytes(out, "tool_choice.disable_parallel_tool_use").Exists(), "`any` never limited the number of calls")
	system := gjson.GetBytes(out, "system").Array()
	require.Len(t, system, 2, "the instruction is appended after the client's system blocks")
	assert.Equal(t, "You are terse.", system[0].Get("text").String())
	assert.Equal(t, "ephemeral", system[0].Get("cache_control.type").String(), "the client's cache breakpoint is left in place")
	assert.Contains(t, system[1].Get("text").String(), "one of the provided tools")
	assert.False(t, system[1].Get("cache_control").Exists(), "the router breakpoint stays on the client's stable system prefix")
}

func TestForcedToolChoiceInstructionDoesNotTakeRouterCacheBreakpoint(t *testing.T) {
	for _, choice := range []string{`{"type":"tool","name":"ping"}`, `{"type":"tool","name":"lookup"}`} {
		body := []byte(`{"model":"claude-sonnet-5-5","max_tokens":1200,"system":[{"type":"text","text":"You are terse."}],"tools":` + forcedToolTools + `,"tool_choice":` + choice + `,"messages":[{"role":"user","content":"Say hello."}]}`)
		out := prepareAnthropicForModel(t, body, "claude-sonnet-5-5")

		system := gjson.GetBytes(out, "system").Array()
		require.Len(t, system, 2, choice)
		assert.Equal(t, "ephemeral", system[0].Get("cache_control.type").String(), "the router breakpoint caches the client's system text, which every forced tool shares: %s", choice)
		assert.False(t, system[1].Get("cache_control").Exists(), "the per-tool instruction stays outside the cached prefix: %s", choice)
	}
}

func TestForcedAnyToolChoiceKeepsClientParallelLimit(t *testing.T) {
	body := []byte(`{"model":"claude-sonnet-5-5","max_tokens":1200,"tools":` + forcedToolTools + `,"tool_choice":{"type":"any","disable_parallel_tool_use":true},"messages":[{"role":"user","content":"Say hello."}]}`)
	out := prepareAnthropicForModel(t, body, "claude-sonnet-5-5")

	assert.Equal(t, "auto", gjson.GetBytes(out, "tool_choice.type").String())
	assert.True(t, gjson.GetBytes(out, "tool_choice.disable_parallel_tool_use").Bool())
	assert.Contains(t, lastSystemText(out), "one of the provided tools")
}

func TestForcedToolChoiceFromOpenAIKeepsIntentOnAutoOnlyModels(t *testing.T) {
	tools := `[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}},{"type":"function","function":{"name":"ping","parameters":{"type":"object"}}}]`
	cases := map[string]struct {
		choice      string
		instruction string
		oneCall     bool
	}{
		"named":    {choice: `{"type":"function","function":{"name":"ping"}}`, instruction: "`ping`", oneCall: true},
		"required": {choice: `"required"`, instruction: "one of the provided tools"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			body := []byte(`{"model":"gpt-5","messages":[{"role":"system","content":"You are terse."},{"role":"user","content":"Say hello."}],"tools":` + tools + `,"tool_choice":` + tc.choice + `}`)
			out := prepareOpenAIToAnthropicForModel(t, body, "claude-sonnet-5-5")

			assert.Equal(t, "auto", gjson.GetBytes(out, "tool_choice.type").String())
			assert.False(t, gjson.GetBytes(out, "tool_choice.name").Exists())
			assert.Equal(t, tc.oneCall, gjson.GetBytes(out, "tool_choice.disable_parallel_tool_use").Bool())
			assert.Contains(t, lastSystemText(out), tc.instruction)
		})
	}
}

func TestForcedToolChoiceUntouchedOnCapableModel(t *testing.T) {
	body := []byte(`{"model":"claude-haiku-5-5","max_tokens":1200,"system":"You are terse.","tools":` + forcedToolTools + `,"tool_choice":{"type":"tool","name":"ping"},"messages":[{"role":"user","content":"Say hello."}]}`)
	out := prepareAnthropicForModel(t, body, "claude-haiku-5-5")

	assert.Equal(t, "tool", gjson.GetBytes(out, "tool_choice.type").String())
	assert.Equal(t, "ping", gjson.GetBytes(out, "tool_choice.name").String())
	assert.Equal(t, "You are terse.", lastSystemText(out))
}

func TestUnforcedToolChoiceAddsNoInstructionOnAutoOnlyModel(t *testing.T) {
	for _, choice := range []string{`{"type":"auto"}`, `{"type":"none"}`} {
		body := []byte(`{"model":"claude-sonnet-5-5","max_tokens":1200,"system":"You are terse.","tools":` + forcedToolTools + `,"tool_choice":` + choice + `,"messages":[{"role":"user","content":"Say hello."}]}`)
		out := prepareAnthropicForModel(t, body, "claude-sonnet-5-5")

		assert.Equal(t, "You are terse.", lastSystemText(out), choice)
		assert.False(t, gjson.GetBytes(out, "tool_choice.disable_parallel_tool_use").Exists(), choice)
	}
}

func TestForcedToolChoiceInstructionUsesUpstreamToolName(t *testing.T) {
	body := []byte(`{"model":"claude-sonnet-5-5","max_tokens":1200,"tools":[{"name":"files.read","input_schema":{"type":"object"}}],"tool_choice":{"type":"tool","name":"files.read"},"messages":[{"role":"user","content":"Read it."}]}`)
	out := prepareAnthropicForModel(t, body, "claude-sonnet-5-5")

	upstreamName := gjson.GetBytes(out, "tools.0.name").String()
	require.NotEmpty(t, upstreamName)
	assert.Contains(t, lastSystemText(out), "`"+upstreamName+"`", "the instruction names the tool as the upstream model sees it")
}
