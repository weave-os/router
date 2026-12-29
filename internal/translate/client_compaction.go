package translate

import (
	"fmt"

	"weave-os/router/internal/jsonpath"
)

func (e *RequestEnvelope) AppendClientCompactionInstruction(instruction string) error {
	messages := jsonpath.GetBytes(e.body, "messages")
	if !messages.IsArray() || len(messages.Array()) == 0 {
		return fmt.Errorf("client compaction requires conversation messages")
	}
	updated, err := jsonpath.SetBytes(e.body, "messages.-1", map[string]string{"role": "user", "content": instruction})
	if err != nil {
		return fmt.Errorf("append client compaction instruction: %w", err)
	}
	e.setBody(updated)
	return nil
}

func (e *RequestEnvelope) DisableParallelToolUse() (bool, error) {
	if !e.HasTools() {
		return false, nil
	}
	kind, _ := anthropicToolChoice(e.body)
	if kind == toolChoiceNone || kind == toolChoiceUnrecognized {
		return false, nil
	}
	if jsonpath.GetBytes(e.body, "tool_choice.disable_parallel_tool_use").Bool() {
		return false, nil
	}
	updated := e.body
	var err error
	if kind == toolChoiceAbsent {
		updated, err = jsonpath.SetBytes(updated, "tool_choice.type", "auto")
		if err != nil {
			return false, fmt.Errorf("set recovery tool choice: %w", err)
		}
	}
	updated, err = jsonpath.SetBytes(updated, "tool_choice.disable_parallel_tool_use", true)
	if err != nil {
		return false, fmt.Errorf("disable parallel tool use: %w", err)
	}
	e.setBody(updated)
	return true, nil
}

func writeOpenAIParallelToolCallsFromAnthropic(jw *jsonWriter, body []byte) {
	if disabled := jsonpath.GetBytes(body, "tool_choice.disable_parallel_tool_use"); isJSONBool(disabled) && hasNonEmptyTools(body) {
		jw.Key("parallel_tool_calls")
		jw.Bool(!disabled.Bool())
	}
}
