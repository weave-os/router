package translate

import (
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestPrepareAnthropic_NamedToolChoiceDowngrade(t *testing.T) {
	testAnthropicToolChoiceDowngrade(t, `{"type":"tool","name":"ping"}`, "Respond only by calling the `ping` tool", true)
}

func TestPrepareAnthropic_AnyToolChoiceDowngrade(t *testing.T) {
	testAnthropicToolChoiceDowngrade(t, `{"type":"any"}`, "Respond only by calling a tool", false)
}

func testAnthropicToolChoiceDowngrade(t *testing.T, choice, instruction string, named bool) {
	t.Helper()
	env, err := ParseAnthropic([]byte(`{
		"system":[{"type":"text","text":"Keep the response short."}],
		"messages":[{"role":"user","content":"Check availability."}],
		"tools":[{"name":"ping","input_schema":{"type":"object"}}],
		"tool_choice":` + choice + `
	}`))
	require.NoError(t, err)
	assertAnthropicToolChoiceDowngrade(t, env, instruction, named)
}

func assertAnthropicToolChoiceDowngrade(t *testing.T, env *RequestEnvelope, instruction string, named bool) {
	t.Helper()
	prepared, err := env.PrepareAnthropic(nil, EmitOptions{
		TargetProvider: providers.ProviderAnthropic,
		Capabilities:   router.NewSpec(router.CapAutoToolChoiceOnly),
	})
	require.NoError(t, err)

	assert.Equal(t, "auto", gjson.GetBytes(prepared.Body, "tool_choice.type").String())
	if named {
		assert.Equal(t, "true", gjson.GetBytes(prepared.Body, "tool_choice.disable_parallel_tool_use").Raw)
	} else {
		assert.False(t, gjson.GetBytes(prepared.Body, "tool_choice.disable_parallel_tool_use").Bool())
	}
	system := gjson.GetBytes(prepared.Body, "system")
	assert.Equal(t, "Keep the response short.", system.Get("0.text").String())
	assert.Contains(t, system.Get("1.text").String(), instruction)

	assert.Condition(t, func() bool {
		for _, change := range prepared.Stats.Transformations {
			if change.Path == "tool_choice" && change.Action == providers.TransformationRewritten {
				return true
			}
		}
		return false
	}, "prepared request must report the tool_choice rewrite")
}

func TestPrepareAnthropic_OpenAIToolChoiceDowngrade(t *testing.T) {
	for _, tc := range []struct {
		name        string
		choice      string
		instruction string
		named       bool
	}{
		{"required", `"required"`, "Respond only by calling a tool", false},
		{"named", `{"type":"function","function":{"name":"ping"}}`, "Respond only by calling the `ping` tool", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, err := ParseOpenAI([]byte(`{
				"messages":[{"role":"system","content":"Keep the response short."},{"role":"user","content":"Check availability."}],
				"tools":[{"type":"function","function":{"name":"ping","parameters":{"type":"object"}}}],
				"tool_choice":` + tc.choice + `
			}`))
			require.NoError(t, err)
			assertAnthropicToolChoiceDowngrade(t, env, tc.instruction, tc.named)
		})
	}
}
