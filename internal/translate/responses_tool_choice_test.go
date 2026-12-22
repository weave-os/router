package translate_test

import (
	"net/http"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Responses names a forced function as {"type":"function","name":X}; Chat
// Completions needs {"type":"function","function":{"name":X}}. Passed through
// in the Responses shape, every downstream emitter reads the choice as
// unrecognized and the forced tool is silently dropped.
func TestResponsesToChatCompletions_NamedToolChoiceUsesChatShape(t *testing.T) {
	for _, tc := range []struct {
		name   string
		choice string
	}{
		{name: "responses shape", choice: `{"type":"function","name":"get_weather"}`},
		{name: "chat shape", choice: `{"type":"function","function":{"name":"get_weather"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{
				"model": "gpt-5",
				"input": "weather in paris?",
				"tools": [{"type":"function","name":"get_weather","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}],
				"tool_choice": ` + tc.choice + `
			}`)

			out, _, _, err := translate.ResponsesToChatCompletions(body)
			require.NoError(t, err)
			assert.JSONEq(t, `{"type":"function","function":{"name":"get_weather"}}`, gjson.GetBytes(out, "tool_choice").Raw)

			env, err := translate.ParseOpenAI(out)
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-5"})
			require.NoError(t, err)
			assert.JSONEq(t, `{"type":"tool","name":"get_weather"}`, gjson.GetBytes(prep.Body, "tool_choice").Raw)
		})
	}
}

func TestResponsesToChatCompletions_StringToolChoicePassesThrough(t *testing.T) {
	for _, choice := range []string{"auto", "none", "required"} {
		body := []byte(`{
			"model": "gpt-5",
			"input": "hi",
			"tools": [{"type":"function","name":"ping","parameters":{"type":"object"}}],
			"tool_choice": "` + choice + `"
		}`)

		out, _, _, err := translate.ResponsesToChatCompletions(body)
		require.NoError(t, err)
		assert.Equal(t, choice, gjson.GetBytes(out, "tool_choice").Str)
	}
}
