package translate

import (
	"net/http"
	"testing"

	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestTranslationRequirements_RestrictedToolCallers(t *testing.T) {
	for _, tt := range []struct {
		name  string
		tools string
		want  bool
	}{
		{"absent", `[{"name":"lookup","input_schema":{"type":"object"}}]`, false},
		{"direct", `[{"name":"lookup","allowed_callers":["direct"]}]`, false},
		{"empty", `[{"name":"lookup","allowed_callers":[]}]`, true},
		{"code execution", `[{"name":"lookup","allowed_callers":["code_execution_20260120"]}]`, true},
		{"new code execution", `[{"name":"lookup","allowed_callers":["code_execution_20260521"]}]`, true},
		{"mixed", `[{"name":"lookup","allowed_callers":["direct","code_execution_20260120"]}]`, true},
		{"future caller", `[{"name":"lookup","allowed_callers":["future_executor"]}]`, true},
		{"second tool", `[{"name":"first"},{"name":"lookup","allowed_callers":["code_execution_20260120"]}]`, true},
		{"schema property", `[{"name":"lookup","input_schema":{"properties":{"allowed_callers":{"enum":["code_execution_20260120"]}}}}]`, false},
		{"not an array", `[{"name":"lookup","allowed_callers":"code_execution_20260120"}]`, true},
		{"null", `[{"name":"lookup","allowed_callers":null}]`, true},
		{"non-string caller", `[{"name":"lookup","allowed_callers":[42]}]`, true},
		{"empty caller", `[{"name":"lookup","allowed_callers":[""]}]`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			env, err := ParseAnthropic([]byte(`{"messages":[{"role":"user","content":"allowed_callers code_execution_20260120"}],"tools":` + tt.tools + `}`))
			require.NoError(t, err)
			req := env.TranslationRequirements(router.EndpointAnthropicMessages)
			assert.Equal(t, tt.want, req.RestrictedToolCallers)
		})
	}
}

func TestTranslationRequirements_RestrictedToolCallersOnlyFromAnthropic(t *testing.T) {
	env, err := ParseOpenAI([]byte(`{"messages":[{"role":"user","content":"hello"}],"tools":[{"type":"function","function":{"name":"lookup","allowed_callers":["code_execution_20260120"]}}]}`))
	require.NoError(t, err)
	assert.False(t, env.TranslationRequirements(router.EndpointOpenAIChat).RestrictedToolCallers)
}

func TestTranslationRequirements_RestrictedToolCallersIsNotZero(t *testing.T) {
	assert.False(t, (router.TranslationRequirements{RestrictedToolCallers: true}).IsZero())
}

func TestPrepareAnthropic_PreservesRestrictedToolCallers(t *testing.T) {
	const callers = `["direct","code_execution_20260120","code_execution_20260521"]`
	env, err := ParseAnthropic([]byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[{"role":"user","content":"hello"}],"tools":[{"name":"lookup","allowed_callers":` + callers + `,"input_schema":{"type":"object"}}]}`))
	require.NoError(t, err)
	prepared, err := env.PrepareAnthropic(http.Header{}, EmitOptions{TargetModel: "claude-sonnet-4-5"})
	require.NoError(t, err)
	assert.JSONEq(t, callers, gjson.GetBytes(prepared.Body, "tools.0.allowed_callers").Raw)
}
