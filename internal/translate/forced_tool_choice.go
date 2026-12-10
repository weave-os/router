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

func downgradeToolChoiceAndAppendSystem(body []byte, opts EmitOptions) ([]byte, string, error) {
	var err error
	var downgradedFrom string
	if opts.Capabilities.Supports(router.CapAutoToolChoiceOnly) {
		if body, downgradedFrom, err = downgradeForcedToolChoiceBytes(body); err != nil {
			return nil, "", err
		}
	}
	if opts.AppendAutonomySystem {
		body, err = appendAutonomySystem(body)
	}
	return body, downgradedFrom, err
}

func downgradeForcedToolChoiceBytes(body []byte) ([]byte, string, error) {
	tc := gjson.GetBytes(body, "tool_choice")
	if !tc.IsObject() {
		return body, "", nil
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
		return body, "", nil
	}
	out, err := sjson.SetBytes(body, "tool_choice", choice)
	if err != nil {
		return nil, "", fmt.Errorf("downgrade tool_choice: %w", err)
	}
	out, err = appendSystemText(out, instruction)
	return out, tc.Get("type").String(), err
}
