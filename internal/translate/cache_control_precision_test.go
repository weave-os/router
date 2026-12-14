package translate_test

import (
	"fmt"
	"net/http"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func TestPrepareAnthropic_CachePolicyPreservesIntegerToolArguments(t *testing.T) {
	for _, mode := range []string{"inject", "full", "strip_unsupported"} {
		for _, integer := range []string{"9007199254740991", "9007199254740992", "9007199254740993", "9223372036854775807"} {
			t.Run(mode+"/"+integer, func(t *testing.T) {
				body := anthropicIntegerToolHistory(integer)
				if mode != "inject" {
					var err error
					body, err = sjson.SetRawBytes(body, "system", []byte(`[
						{"type":"text","text":"First rule.","cache_control":{"type":"ephemeral"}},
						{"type":"text","text":"Second rule.","cache_control":{"type":"ephemeral"}},
						{"type":"text","text":"Third rule.","cache_control":{"type":"ephemeral"}}
					]`))
					require.NoError(t, err)
					body, err = sjson.SetRawBytes(body, "messages.2.content.0.cache_control", []byte(`{"type":"ephemeral"}`))
					require.NoError(t, err)
				}
				if mode == "strip_unsupported" {
					var err error
					body, err = sjson.SetBytes(body, "system.0.cache_control.scope", "global")
					require.NoError(t, err)
				}
				env, err := translate.ParseAnthropic(body)
				require.NoError(t, err)
				out, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
					TargetModel: "claude-opus-4-8", TargetProvider: providers.ProviderAnthropic,
					Capabilities: router.Lookup("claude-opus-4-8"),
				})
				require.NoError(t, err)
				input := gjson.GetBytes(out.Body, "messages.1.content.0.input")
				assert.Equal(t, integer, input.Get("record_id").Raw)
				assert.Equal(t, integer, input.Get("nested.ids.0").Raw)
				assert.Equal(t, integer, input.Get("text_id").String())
				assert.Equal(t, "ephemeral", gjson.GetBytes(out.Body, "messages.2.content.0.cache_control.type").String())
				assert.False(t, gjson.GetBytes(out.Body, "system.0.cache_control.scope").Exists())
			})
		}
	}
}

func anthropicIntegerToolHistory(integer string) []byte {
	return []byte(fmt.Sprintf(`{
		"model":"claude-opus-4-8","max_tokens":1024,
		"tools":[{"name":"lookup_record","description":"Look up a record by its integer identifier.",
			"input_schema":{"type":"object","properties":{"record_id":{"type":"integer"}},"required":["record_id"]}}],
		"messages":[
			{"role":"user","content":"Look up the record."},
			{"role":"assistant","content":[{"type":"tool_use","id":"call_lookup","name":"lookup_record",
				"input":{"record_id":%[1]s,"nested":{"ids":[%[1]s]},"text_id":"%[1]s"}}]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_lookup","content":"Record found."}]}
		]
	}`, integer))
}
