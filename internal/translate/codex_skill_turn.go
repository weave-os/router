package translate

import (
	"regexp"

	"weave-os/router/internal/jsonpath"
)

type CodexSkillTurn int

const (
	CodexSkillTurnNone CodexSkillTurn = iota
	CodexSkillTurnFeedback
	CodexSkillTurnForceModel
)

func codexSkillTurnFor(input jsonpath.Result) CodexSkillTurn {
	switch {
	case codexForceModelSkillToolOutput(input):
		return CodexSkillTurnForceModel
	case codexFeedbackSkillInvocation(input):
		return CodexSkillTurnFeedback
	default:
		return CodexSkillTurnNone
	}
}

var codexForceModelSkillScript = regexp.MustCompile(`/skills/(force-model|fm|force-parent|unforce-model|ufm)/scripts/emit\.sh`)

func codexForceModelSkillToolOutput(input jsonpath.Result) bool {
	if !input.IsArray() {
		return false
	}
	skillCalls := make(map[string]struct{})
	matched := false
	for _, item := range input.Array() {
		switch item.Get("type").Str {
		case "message":
			if item.Get("role").Str == "user" && !codexFeedbackSkillInstructions(item.Get("content")) {
				clear(skillCalls)
				matched = false
			}
		case "function_call", "custom_tool_call":
			if codexForceModelSkillScript.MatchString(item.Get("input").Str + item.Get("arguments").Str) {
				skillCalls[item.Get("call_id").Str] = struct{}{}
			}
		case "function_call_output", "custom_tool_call_output":
			_, matched = skillCalls[item.Get("call_id").Str]
		}
	}
	return matched
}
