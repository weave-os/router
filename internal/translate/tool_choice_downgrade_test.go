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
	env, err := ParseAnthropic([]byte(`{
		"system":[{"type":"text","text":"Keep the response short."}],
		"messages":[{"role":"user","content":"Check availability."}],
		"tools":[{"name":"ping","input_schema":{"type":"object"}}],
		"tool_choice":{"type":"tool","name":"ping"}
	}`))
	require.NoError(t, err)

	prepared, err := env.PrepareAnthropic(nil, EmitOptions{
		TargetProvider: providers.ProviderAnthropic,
		Capabilities:   router.NewSpec(router.CapAutoToolChoiceOnly),
	})
	require.NoError(t, err)

	assert.Equal(t, "auto", gjson.GetBytes(prepared.Body, "tool_choice.type").String())
	assert.Equal(t, "true", gjson.GetBytes(prepared.Body, "tool_choice.disable_parallel_tool_use").Raw)
	system := gjson.GetBytes(prepared.Body, "system")
	assert.Equal(t, "Keep the response short.", system.Get("0.text").String())
	assert.Contains(t, system.Get("1.text").String(), "Respond only by calling the `ping` tool")

	assert.Condition(t, func() bool {
		for _, change := range prepared.Stats.Transformations {
			if change.Path == "tool_choice" && change.Action == providers.TransformationRewritten {
				return true
			}
		}
		return false
	}, "prepared request must report the tool_choice rewrite")
}
