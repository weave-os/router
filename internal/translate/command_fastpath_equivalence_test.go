package translate

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const forcedFullScanMember = `"unrelated":"\u0041",`

func requireSameCleanupAsFullScan(t *testing.T, members string, strip func([]byte) ([]byte, error)) []byte {
	t.Helper()
	fast := []byte(`{` + members + `}`)
	original := bytes.Clone(fast)
	fastOut, err := strip(fast)
	require.NoError(t, err)
	require.Equal(t, original, fast)
	fullOut, err := strip([]byte(`{` + forcedFullScanMember + members + `}`))
	require.NoError(t, err)
	require.Equal(t, `{`+forcedFullScanMember+string(fastOut[1:]), string(fullOut))
	return fastOut
}

func TestResponsesToolCommandFastPathRecognizesEveryParsedForm(t *testing.T) {
	for _, command := range []string{
		"/force-model gpt-5", "$force-model gpt-5", "/fm gpt-5", "$fm gpt-5",
		"/force-parent gpt-5", "$force-parent gpt-5",
		"/unforce-model", "$unforce-model", "/ufm", "$ufm",
		"/router-feedback slow", "$router-feedback slow", "/rf", "$rf",
		"/rf+", "$rf+ good", "/rf-", "$rf- bad", "/rf👍", "$rf👎 bad",
	} {
		t.Run(command, func(t *testing.T) {
			for _, output := range []string{command, "Script completed\nOutput:\n" + command} {
				members := `"input":[{"type":"function_call_output","call_id":"call_1","output":` + string(appendJSONStringNoHTMLEscape(nil, output)) + `}]`
				stripped := requireSameCleanupAsFullScan(t, members, func(body []byte) ([]byte, error) {
					return StripDirectivesFromResponsesInput(body, false)
				})
				assert.NotContains(t, string(stripped), command)
				assert.Contains(t, string(stripped), `"call_id":"call_1"`)
			}
		})
	}
}

func TestResponsesHistoricalFastPathRecognizesWrappedDirectives(t *testing.T) {
	for _, directive := range []string{
		"/model opus",
		"$weave-subagents on",
		"<user_query>\n/force-model gpt-5\n</user_query>",
		"[$force-model](/home/user/.codex/skills/force-model/SKILL.md) gpt-5",
		"`$rf +`",
		"$router-session",
		"/router-help",
		"$list-models",
	} {
		t.Run(directive, func(t *testing.T) {
			members := `"input":[{"role":"user","content":` + string(appendJSONStringNoHTMLEscape(nil, directive)) + `},{"role":"user","content":"follow-up"}]`
			stripped := requireSameCleanupAsFullScan(t, members, func(body []byte) ([]byte, error) {
				return StripDirectivesFromResponsesInput(body, true)
			})
			assert.JSONEq(t, `{"input":[{"role":"user","content":"follow-up"}]}`, string(stripped))
		})
	}
}

func TestResponsesHistoricalFastPathKeepsSubagentTextForOtherClients(t *testing.T) {
	body := []byte(`{"input":[{"role":"user","content":"$weave-subagents on"},{"role":"user","content":"follow-up"}]}`)
	stripped, err := StripDirectivesFromResponsesInput(body, false)
	require.NoError(t, err)
	assert.Equal(t, string(body), string(stripped))
}

func TestStripHistoricalCommandsKeepsThreadDiscriminatorOnFastPath(t *testing.T) {
	for name, member := range map[string]string{"fast path": "", "full scan": forcedFullScanMember} {
		t.Run(name, func(t *testing.T) {
			env, err := ParseOpenAI([]byte(`{` + member + `"model":"m","messages":[{"role":"user","content":"first turn"},{"role":"assistant","content":"ok"},{"role":"user","content":"next"}]}`))
			require.NoError(t, err)
			removed, err := env.StripHistoricalCommands(true)
			require.NoError(t, err)
			assert.Zero(t, removed)
			require.NotNil(t, env.threadDiscriminator)
			assert.Equal(t, "first turn", *env.threadDiscriminator)
		})
	}
}

func TestStripRouterReasoningKeepsReplayableItems(t *testing.T) {
	native := `{"type":"reasoning","id":"rs_native","summary":[],"encrypted_content":"abc"}`
	encryptedRouterID := `{"type":"reasoning","id":"rs_router_1","summary":[],"encrypted_content":"abc"}`
	malformedCarrier := `{"type":"reasoning","id":"rs_gsig_1","summary":[],"encrypted_content":"` + geminiSignatureCarrierContentPrefix + `call_1:!!"}`
	routerItem := `{"type":"reasoning","id":"rs_router_2","summary":[],"content":null}`
	carrier := `{"type":"reasoning","id":"rs_gsig_2","summary":[],"encrypted_content":"` + geminiSignatureCarrierContent("call_1", "sig") + `"}`

	stripped := requireSameCleanupAsFullScan(t,
		`"input":[`+routerItem+`,`+native+`,`+carrier+`,`+encryptedRouterID+`,`+malformedCarrier+`,`+routerItem+`],"stream":true`,
		StripRouterReasoningFromResponsesInput)
	assert.Equal(t, `{"input":[`+native+`,`+encryptedRouterID+`,`+malformedCarrier+`],"stream":true}`, string(stripped))

	emptied := requireSameCleanupAsFullScan(t, `"input":[ `+routerItem+` , `+carrier+` ]`, StripRouterReasoningFromResponsesInput)
	assert.JSONEq(t, `{"input":[]}`, string(emptied))
}

func TestResponsesCleanupLeavesUnsupportedInputShapesAlone(t *testing.T) {
	strips := map[string]func([]byte) ([]byte, error){
		"reasoning":     StripRouterReasoningFromResponsesInput,
		"tool commands": StripRouterCommandsFromResponsesInput,
		"outcomes":      StripCommandOutcomesFromResponsesInput,
		"history": func(body []byte) ([]byte, error) {
			return StripHistoricalCommandsFromResponsesInput(body, true)
		},
		"directives": func(body []byte) ([]byte, error) {
			return StripDirectivesFromResponsesInput(body, true)
		},
	}
	for name, strip := range strips {
		t.Run(name, func(t *testing.T) {
			for _, input := range []string{
				`"/force-model gpt-5"`, `null`, `[]`, `7`,
				`{"type":"reasoning","id":"rs_router_1"}`,
				`[null,7,"$rf good",[],{}]`,
				`[{"type":"function_call_output","call_id":"call_1"},{"type":"function_call_output","call_id":"call_2","output":{"text":"/fm gpt-5"}}]`,
				`[{"type":"custom_tool_call_output","call_id":"call_3","output":[null,{"type":"input_text"},{"type":"input_text","text":7},{"type":"output_text","text":"/fm gpt-5"}]}]`,
			} {
				body := []byte(`{` + forcedFullScanMember + `"input":` + input + `}`)
				out, err := strip(body)
				require.NoError(t, err)
				assert.Same(t, &body[0], &out[0], input)
			}
			missing := []byte(`{` + forcedFullScanMember + `"note":"rs_router_1 /fm x"}`)
			out, err := strip(missing)
			require.NoError(t, err)
			assert.Same(t, &missing[0], &out[0])
		})
	}
}
