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
var devinSkillCommand = regexp.MustCompile(`^/[a-zA-Z0-9_ ./-]+/skills/(fm|force-model|force-parent|ufm|unforce-model)/scripts/emit\.sh$`)
var devinLiteralWord = regexp.MustCompile(`^("[a-zA-Z0-9_ ./@:+\[\]-]+"|'[a-zA-Z0-9_ ./@:+\[\]-]+'|[a-zA-Z0-9_./@:+\[\]-]+)(?:[ \t]+|$)`)

func devinSkillWords(command string) []string {
	var words []string
	for command != "" {
		match := devinLiteralWord.FindStringSubmatch(command)
		if match == nil {
			return nil
		}
		words = append(words, strings.Trim(match[1], `"'`))
		command = command[len(match[0]):]
	}
	return words
}

func (r *ResponsesConversion) NormalizeDevinForceModelSkill() error {
	if !bytes.Contains(r.Body, []byte("Output from command in shell ")) {
		return nil
	}
	env := RequestEnvelope{body: r.Body, format: FormatOpenAI}
	projected := env.WithoutDevinSkillsCatalogs()
	messages := gjson.GetBytes(projected.body, "messages").Array()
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
	body, err := sjson.SetBytes(projected.body, "messages."+strconv.Itoa(last)+".content", directive)
	if err != nil {
		return fmt.Errorf("normalize Desktop skill output: %w", err)
	}
	r.Body = body
	r.CodexSkill = CodexSkillTurnForceModel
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
	words := devinSkillWords(strings.TrimSpace(command))
	if len(words) == 0 {
		return ""
	}
	commandMatch := devinSkillCommand.FindStringSubmatch(words[0])
	outputMatch := devinExecResult.FindStringSubmatch(strings.ReplaceAll(output, "\r\n", "\n"))
	if commandMatch == nil || outputMatch == nil || !devinSkillInvocation(history, commandMatch[1]) {
		return ""
	}
	args := strings.Join(words[1:], " ")
	expected := "/force-model " + args
	switch commandMatch[1] {
	case "force-parent":
		if len(words) != 2 {
			return ""
		}
		expected = "/force-parent " + args
	case "ufm", "unforce-model":
		if args != "" {
			return ""
		}
		expected = "/unforce-model"
	}
	if outputMatch[1] != expected || strings.TrimSpace(expected) != expected {
		return ""
	}
	return expected
}
