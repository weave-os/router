package translate_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/translate"
)

func TestStripTrailingCommandFromResponsesInput(t *testing.T) {
	cases := map[string]struct {
		body, path, want string
	}{
		"string input keeps the prompt": {
			body: `{"input":"/force-model gpt-5\nsummarise the diff"}`,
			path: "input", want: "summarise the diff",
		},
		"latest user message only": {
			body: `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"/force-model gpt-4o\nolder"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]},{"type":"message","role":"user","content":[{"type":"input_text","text":"/force-model gpt-5\nsummarise the diff"}]}]}`,
			path: "input.2.content.0.text", want: "summarise the diff",
		},
		"bare command is left for the acknowledgement": {
			body: `{"input":"/force-model gpt-5"}`,
			path: "input", want: "/force-model gpt-5",
		},
		"no command is untouched": {
			body: `{"input":"summarise the diff"}`,
			path: "input", want: "summarise the diff",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := translate.StripTrailingCommandFromResponsesInput([]byte(tc.body))
			require.NoError(t, err)
			assert.Equal(t, tc.want, gjson.GetBytes(out, tc.path).String())
		})
	}
	out, err := translate.StripTrailingCommandFromResponsesInput([]byte(cases["latest user message only"].body))
	require.NoError(t, err)
	assert.Equal(t, "/force-model gpt-4o\nolder", gjson.GetBytes(out, "input.0.content.0.text").String(), "history is left to the historical stripper")
}

// After a next-line prompt continues into a tool loop, the client resends that
// user message on every tool turn; the command line must stay stripped there.
func TestStripHistoricalCommandsStripsNextLinePromptOnToolTurns(t *testing.T) {
	chat := []byte(`{"model":"gpt-5","messages":[
		{"role":"user","content":"/force-model gpt-5\nlist the files"},
		{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"ls","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"c1","content":"a.txt"}]}`)
	env, err := translate.ParseOpenAI(chat)
	require.NoError(t, err)
	_, err = env.StripHistoricalCommands(false)
	require.NoError(t, err)
	prepared, err := env.PrepareOpenAI(nil, translate.EmitOptions{TargetModel: "gpt-5"})
	require.NoError(t, err)
	assert.Equal(t, "list the files", gjson.GetBytes(prepared.Body, "messages.0.content").String())
	assert.Equal(t, int64(3), gjson.GetBytes(prepared.Body, "messages.#").Int())

	responses := []byte(`{"input":[
		{"type":"message","role":"user","content":[{"type":"input_text","text":"/force-model gpt-5\nlist the files"}]},
		{"type":"function_call","call_id":"c1","name":"ls","arguments":"{}"},
		{"type":"function_call_output","call_id":"c1","output":"a.txt"}]}`)
	out, err := translate.StripHistoricalCommandsFromResponsesInput(responses, false)
	require.NoError(t, err)
	assert.Equal(t, "list the files", gjson.GetBytes(out, "input.0.content.0.text").String())
	assert.Equal(t, int64(3), gjson.GetBytes(out, "input.#").Int())
}

// A command with no prompt after it stays as sent: skill flows read it while
// their tool call runs.
func TestStripHistoricalCommandsKeepsBareCommandOnToolTurns(t *testing.T) {
	chat := []byte(`{"model":"gpt-5","messages":[
		{"role":"user","content":"/force-model gpt-5"},
		{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"bash","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"c1","content":"/force-model gpt-5"}]}`)
	env, err := translate.ParseOpenAI(chat)
	require.NoError(t, err)
	_, err = env.StripHistoricalCommands(false)
	require.NoError(t, err)
	prepared, err := env.PrepareOpenAI(nil, translate.EmitOptions{TargetModel: "gpt-5"})
	require.NoError(t, err)
	assert.Equal(t, "/force-model gpt-5", gjson.GetBytes(prepared.Body, "messages.0.content").String())
}

func TestStripHistoricalCommandsStripsNextLinePromptOnLegacyFunctionTurns(t *testing.T) {
	chat := []byte(`{"model":"gpt-5","messages":[
		{"role":"user","content":"/force-model gpt-5\nlist the files"},
		{"role":"assistant","content":null,"function_call":{"name":"ls","arguments":"{}"}},
		{"role":"function","name":"ls","content":"a.txt"}]}`)
	env, err := translate.ParseOpenAI(chat)
	require.NoError(t, err)
	_, err = env.StripHistoricalCommands(false)
	require.NoError(t, err)
	prepared, err := env.PrepareOpenAI(nil, translate.EmitOptions{TargetModel: "gpt-5"})
	require.NoError(t, err)
	assert.Equal(t, "list the files", gjson.GetBytes(prepared.Body, "messages.0.content").String())
}

// Only text after the command is the user's prompt; an IDE wrapper block before
// a bare command must not make the turn continue.
func TestExtractForceModelCommandPromptIgnoresLeadingWrapper(t *testing.T) {
	cases := map[string]struct {
		text      string
		hasPrompt bool
	}{
		"wrapper then bare command":   {"<ide_opened_file>The user opened a.go</ide_opened_file>\n/force-model gpt-5", false},
		"wrapper, command and prompt": {"<ide_opened_file>The user opened a.go</ide_opened_file>\n/force-model gpt-5\nfix the test", true},
		"bare command":                {"/force-model gpt-5", false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			text, err := json.Marshal(tc.text)
			require.NoError(t, err)
			env, err := translate.ParseAnthropic([]byte(`{"model":"x","messages":[{"role":"user","content":` + string(text) + `}]}`))
			require.NoError(t, err)
			res, found := env.ExtractForceModelCommand()
			require.True(t, found)
			assert.Equal(t, "gpt-5", res.Model)
			assert.Equal(t, tc.hasPrompt, res.HasPrompt)
		})
	}
}

// A command followed only by text the client injects is a bare command: the
// trailing message is left for the acknowledgement path.
func TestStripTrailingCommandFromResponsesInputKeepsInjectedOnlyTurn(t *testing.T) {
	body := []byte(`{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"/force-model gpt-5\n<system-reminder>context</system-reminder>"}]}]}`)
	out, err := translate.StripTrailingCommandFromResponsesInput(body)
	require.NoError(t, err)
	assert.Equal(t, string(body), string(out))
}
