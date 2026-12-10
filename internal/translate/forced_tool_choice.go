package translate

import (
	"fmt"

	"weave-os/router/internal/router"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const forcedAnyToolInstruction = "This request requires a tool call. Respond by calling one of the provided tools."

func forcedNamedToolInstruction(name string) string {
	return "This request requires a tool call. Respond only by calling the `" + name + "` tool."
}

func downgradeToolChoiceAndAppendSystem(body []byte, opts EmitOptions) ([]byte, error) {
	var err error
	if opts.Capabilities.Supports(router.CapAutoToolChoiceOnly) {
		if body, err = downgradeForcedToolChoiceBytes(body); err != nil {
			return nil, err
		}
	}
	if opts.AppendAutonomySystem {
		return appendAutonomySystem(body)
	}
	return body, nil
}

func downgradeForcedToolChoiceBytes(body []byte) ([]byte, error) {
	tc := gjson.GetBytes(body, "tool_choice")
	if !tc.IsObject() {
		return body, nil
	}
	var instruction string
	disableParallel := tc.Get("disable_parallel_tool_use")
	choice := map[string]any{"type": "auto"}
	switch tc.Get("type").String() {
	case "any":
		instruction = forcedAnyToolInstruction
		if disableParallel.Exists() {
			choice["disable_parallel_tool_use"] = disableParallel.Value()
		}
	case "tool":
		instruction = forcedAnyToolInstruction
		if name := tc.Get("name").String(); name != "" {
			instruction = forcedNamedToolInstruction(name)
		}
		choice["disable_parallel_tool_use"] = true
	default:
		return body, nil
	}
	out, err := sjson.SetBytes(body, "tool_choice", choice)
	if err != nil {
		return nil, fmt.Errorf("downgrade tool_choice: %w", err)
	}
	return appendSystemText(out, instruction)
}
