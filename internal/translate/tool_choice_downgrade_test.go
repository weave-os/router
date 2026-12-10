package translate_test

import (
	"net/http"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func toolChoiceDowngrade(t *testing.T, prep providers.PreparedRequest) (providers.RequestTransformation, bool) {
	t.Helper()
	var found []providers.RequestTransformation
	for _, transform := range prep.Stats.Transformations {
		if transform.Code == translate.TransformToolChoiceDowngraded {
			found = append(found, transform)
		}
	}
	require.LessOrEqual(t, len(found), 1)
	if len(found) == 0 {
		return providers.RequestTransformation{}, false
	}
	return found[0], true
}

func TestPrepareAnthropicReportsForcedToolChoiceDowngrade(t *testing.T) {
	cases := map[string]struct {
		choice string
		reason string
	}{
		"named tool":   {choice: `{"type":"tool","name":"ping"}`, reason: "tool->auto"},
		"unnamed tool": {choice: `{"type":"tool"}`, reason: "tool->auto"},
		"any tool":     {choice: `{"type":"any"}`, reason: "any->auto"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			body := []byte(`{"model":"claude-sonnet-5-5","max_tokens":1200,"tools":[{"name":"ping","input_schema":{"type":"object"}}],"tool_choice":` + tc.choice + `,"messages":[{"role":"user","content":"Say hello."}]}`)
			env, err := translate.ParseAnthropic(body)
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-5-5", Capabilities: router.Lookup("claude-sonnet-5-5")})
			require.NoError(t, err)

			assert.Equal(t, "auto", gjson.GetBytes(prep.Body, "tool_choice.type").String(), "the report and the emitted choice come from the same rewrite")
			transform, ok := toolChoiceDowngrade(t, prep)
			require.True(t, ok, "a forced choice rewritten to auto must be reported")
			assert.Equal(t, providers.TransformationRewritten, transform.Action)
			assert.Equal(t, providers.TransformationWarn, transform.Severity)
			assert.Equal(t, "tool_choice", transform.Path)
			assert.Equal(t, tc.reason, transform.Reason)
		})
	}
}

func TestPrepareAnthropicReportsOpenAIForcedToolChoiceDowngrade(t *testing.T) {
	cases := map[string]struct {
		choice string
		reason string
	}{
		"named function": {choice: `{"type":"function","function":{"name":"ping"}}`, reason: "function->auto"},
		"required":       {choice: `"required"`, reason: "required->auto"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			body := []byte(`{"model":"gpt-5","messages":[{"role":"user","content":"Say hello."}],"tools":[{"type":"function","function":{"name":"ping","parameters":{"type":"object"}}}],"tool_choice":` + tc.choice + `}`)
			env, err := translate.ParseOpenAI(body)
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-5-5", Capabilities: router.Lookup("claude-sonnet-5-5")})
			require.NoError(t, err)

			assert.Equal(t, "auto", gjson.GetBytes(prep.Body, "tool_choice.type").String())
			transform, ok := toolChoiceDowngrade(t, prep)
			require.True(t, ok)
			assert.Equal(t, tc.reason, transform.Reason)
		})
	}
}

func TestPrepareAnthropicReportsNoDowngradeWhenChoiceIsKept(t *testing.T) {
	cases := map[string]struct {
		model  string
		choice string
	}{
		"capable model keeps a forced choice": {model: "claude-haiku-5-5", choice: `{"type":"tool","name":"ping"}`},
		"auto is not a downgrade":             {model: "claude-sonnet-5-5", choice: `{"type":"auto"}`},
		"none is not a downgrade":             {model: "claude-sonnet-5-5", choice: `{"type":"none"}`},
		"absent is not a downgrade":           {model: "claude-sonnet-5-5"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			choice := ""
			if tc.choice != "" {
				choice = `,"tool_choice":` + tc.choice
			}
			body := []byte(`{"model":"` + tc.model + `","max_tokens":1200,"tools":[{"name":"ping","input_schema":{"type":"object"}}]` + choice + `,"messages":[{"role":"user","content":"Say hello."}]}`)
			env, err := translate.ParseAnthropic(body)
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: tc.model, Capabilities: router.Lookup(tc.model)})
			require.NoError(t, err)

			_, ok := toolChoiceDowngrade(t, prep)
			assert.False(t, ok)
		})
	}
}
