package translate

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/jsonpath"
)

func TestDevinForceModelRequiresMatchingSuccessfulSkill(t *testing.T) {
	const body = `{"messages":[
		{"role":"user","content":"<!-- weave-router managed fm skill --> Run this skill. opus"},
		{"role":"assistant","tool_calls":[{"id":"a","function":{"name":"exec","arguments":"{\"command\":\"/home/dev/.codex/skills/fm/scripts/emit.sh opus\"}"}}]},
		{"role":"tool","tool_call_id":"a","content":"Output from command in shell a123:\n /force-model opus\n\n\nExit code: 0"}
	]}`
	for _, tc := range []struct{ name, old, replacement string }{
		{"failed command", "Exit code: 0", "Exit code: 1"},
		{"extra output", "opus\\n", "opus\\nother output\\n"},
		{"wrong skill", "managed fm", "managed ufm"},
		{"unrelated script", "emit.sh", "print.sh"},
		{"ordinary command", "/home/dev/.codex/skills/fm/scripts/emit.sh", "echo"},
		{"wrong tool", `"exec"`, `"read"`},
		{"wrong call ID", `"tool_call_id":"a"`, `"tool_call_id":"b"`},
		{"different model", "/force-model opus", "/force-model sonnet"},
		{"replayed result", "Exit code: 0\"}", `Exit code: 0"},{"role":"user","content":"continue"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := strings.Replace(body, tc.old, tc.replacement, 1)
			require.NotEqual(t, body, input)
			c := ResponsesConversion{Body: []byte(input)}
			require.NoError(t, c.NormalizeDevinForceModelSkill())
			assert.Equal(t, CodexSkillTurnNone, c.CodexSkill)
			assert.Equal(t, input, string(c.Body))
		})
	}
}

func TestDevinParentAndClearSkills(t *testing.T) {
	for _, tc := range []struct{ skill, args, directive string }{
		{"force-parent", " opus", "/force-parent opus"},
		{"ufm", "", "/unforce-model"},
		{"unforce-model", "", "/unforce-model"},
	} {
		t.Run(tc.skill, func(t *testing.T) {
			history := jsonpath.Parse(`[{"role":"user","content":"<!-- weave-router managed ` + tc.skill + ` skill -->"}]`).Array()
			command := "/home/dev/.codex/skills/" + tc.skill + "/scripts/emit.sh" + tc.args
			output := "Output from command in shell abc:\n " + tc.directive + "\n\n\nExit code: 0"
			assert.Equal(t, tc.directive, devinSkillDirective(history, command, output))
		})
	}
}

func TestDevinQuotedSkillCommand(t *testing.T) {
	const path = "/home/dev/.codex/skills/fm/scripts/emit.sh"
	history := jsonpath.Parse(`[{"role":"user","content":"<!-- weave-router managed fm skill -->"}]`).Array()
	for _, tc := range []struct{ command, model string }{
		{`"` + path + `" opus`, "opus"},
		{`'` + path + `' 'opus' "high"`, "opus high"},
		{path + ` "opus"   'high'`, "opus high"},
		{path + ` "claude-opus-5-5[1m]"`, "claude-opus-5-5[1m]"},
		{path + ` 'claude-opus-5-5[1m]'`, "claude-opus-5-5[1m]"},
		{path + " claude-opus-5-5[1m]", "claude-opus-5-5[1m]"},
		{path + " sol:high", "sol:high"},
		{path + " GPT 6 ASTRA Extra High", "GPT 6 ASTRA Extra High"},
		{path + " astra extra_high", "astra extra_high"},
		{`"/home/dev user/.codex/skills/fm/scripts/emit.sh" opus`, "opus"},
	} {
		expected := "/force-model " + tc.model
		output := "Output from command in shell abc:\n " + expected + "\n\n\nExit code: 0"
		assert.Equal(t, expected, devinSkillDirective(history, tc.command, output), tc.command)
	}
	const output = "Output from command in shell abc:\n /force-model opus\n\n\nExit code: 0"
	for _, command := range []string{`"` + path + `' opus`, path + ` "opus'`, path + " opus; true", path + " 'sonnet'"} {
		assert.Empty(t, devinSkillDirective(history, command, output), command)
	}
}
