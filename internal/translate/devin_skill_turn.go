package translate

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var devinExecResult = regexp.MustCompile(`^Output from command in shell [a-zA-Z0-9_-]+:\n ([^\r\n]+)\n+Exit code: 0\n?$`)
var devinSkillCommand = regexp.MustCompile(`^/[a-zA-Z0-9_./-]+/skills/(fm|force-model|force-parent|ufm|unforce-model)/scripts/emit\.sh(?:[ \t]+(.*))?$`)

func (c *ResponsesConversion) NormalizeDevinForceModelSkill() error {
	if !bytes.Contains(c.Body, []byte("Output from command in shell ")) {
		return nil
	}
	messages := gjson.GetBytes(c.Body, "messages").Array()
	if len(messages) < 3 {
		return nil
	}
	last := len(messages) - 1
	output, call := messages[last], messages[last-1]
	if output.Get("role").Str != "tool" || call.Get("role").Str != "assistant" {
		return nil
	}
	id := output.Get("tool_call_id").Str
	calls := call.Get("tool_calls").Array()
	if id == "" || len(calls) != 1 || calls[0].Get("id").Str != id || calls[0].Get("function.name").Str != "exec" {
		return nil
	}
	command := gjson.Get(calls[0].Get("function.arguments").Str, "command").Str
	directive := devinSkillDirective(messages[:last-1], command, output.Get("content").Str)
	if directive == "" {
		return nil
	}
	body, err := sjson.SetBytes(c.Body, "messages."+strconv.Itoa(last)+".content", directive)
	if err != nil {
		return fmt.Errorf("normalize Desktop skill output: %w", err)
	}
	c.Body = body
	c.CodexSkill = CodexSkillTurnForceModel
	return nil
}

func devinSkillInvocation(history []gjson.Result, skill string) bool {
	for i := len(history) - 1; i >= 0; i-- {
		msg := history[i]
		if msg.Get("role").Str == "user" {
			return strings.HasPrefix(strings.TrimSpace(msg.Get("content").Str), "<!-- weave-router managed "+skill+" skill -->")
		}
	}
	return false
}

func devinSkillDirective(history []gjson.Result, command, output string) string {
	script := devinSkillCommand.FindStringSubmatch(strings.TrimSpace(command))
	result := devinExecResult.FindStringSubmatch(strings.ReplaceAll(output, "\r\n", "\n"))
	if script == nil || result == nil || !devinSkillInvocation(history, script[1]) {
		return ""
	}
	args := strings.TrimSpace(script[2])
	if len(args) >= 2 && (args[0] == '\'' || args[0] == '"') && args[len(args)-1] == args[0] {
		args = args[1 : len(args)-1]
	}
	expected := "/force-model " + args
	switch script[1] {
	case "force-parent":
		expected = "/force-parent " + args
	case "ufm", "unforce-model":
		if args != "" {
			return ""
		}
		expected = "/unforce-model"
	}
	if result[1] != expected || strings.TrimSpace(expected) != expected {
		return ""
	}
	return expected
}
