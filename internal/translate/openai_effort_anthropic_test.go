package translate_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

func TestPrepareAnthropic_OpenAIEffort(t *testing.T) {
	const noEffort = ""
	tests := []struct {
		name       string
		target     string
		bodyEffort string
		opts       translate.EmitOptions
		want       string
	}{
		{name: "chat body effort is kept", target: "claude-opus-5-5", bodyEffort: "medium", want: "medium"},
		{name: "responses client effort is kept", target: "claude-opus-5-5", opts: translate.EmitOptions{ClientEffort: "medium"}, want: "medium"},
		{name: "xhigh passes on a capable target", target: "claude-opus-4-8", opts: translate.EmitOptions{ClientEffort: "xhigh"}, want: "xhigh"},
		{name: "xhigh clamps to max", target: "claude-sonnet-4-6", opts: translate.EmitOptions{ClientEffort: "xhigh"}, want: "max"},
		{name: "minimal clamps down to low", target: "claude-opus-5-5", opts: translate.EmitOptions{ClientEffort: "minimal"}, want: "low"},
		{name: "none maps to the lowest always-on level", target: "claude-opus-5-5", opts: translate.EmitOptions{ClientEffort: "none"}, want: "low"},
		{name: "forced effort wins", target: "claude-opus-5-5", opts: translate.EmitOptions{ClientEffort: "medium", ForceEffort: "high"}, want: "high"},
		{name: "escalated effort wins", target: "claude-opus-5-5", bodyEffort: "low", opts: translate.EmitOptions{ForceReasoningEffort: "high"}, want: "high"},
		{name: "auto leaves the target default", target: "claude-opus-5-5", opts: translate.EmitOptions{ClientEffort: "auto"}, want: noEffort},
		{name: "absent effort sends nothing", target: "claude-opus-5-5", want: noEffort},
		{name: "target without effort support sends nothing", target: "claude-haiku-4-5", opts: translate.EmitOptions{ClientEffort: "high"}, want: noEffort},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := map[string]any{"model": "gpt-5.5", "messages": []any{map[string]any{"role": "user", "content": "hi"}}}
			if tt.bodyEffort != "" {
				request["reasoning_effort"] = tt.bodyEffort
			}
			body, err := json.Marshal(request)
			require.NoError(t, err)
			env, err := translate.ParseOpenAI(body)
			require.NoError(t, err)
			opts := tt.opts
			opts.TargetModel = tt.target
			opts.Capabilities = router.Lookup(tt.target)

			prep, err := env.PrepareAnthropic(http.Header{}, opts)
			require.NoError(t, err)

			var out map[string]any
			require.NoError(t, json.Unmarshal(prep.Body, &out))
			assert.NotContains(t, out, "reasoning_effort")
			if tt.want == noEffort {
				assert.NotContains(t, out, "output_config")
				return
			}
			assert.Equal(t, map[string]any{"effort": tt.want}, out["output_config"])
		})
	}
}
