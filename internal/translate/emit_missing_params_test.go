package translate_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

func TestOpenAIToAnthropic_FillsMissingParametersAsInputSchema(t *testing.T) {
	body := []byte(`{"model":"gpt-5","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"ping","description":"no args"}}]}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	p, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-opus-4-8", Capabilities: router.Lookup("claude-opus-4-8")})
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"object","properties":{}}`, gjson.GetBytes(p.Body, "tools.0.input_schema").Raw)
}
