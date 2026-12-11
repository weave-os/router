package translate

import (
	"encoding/json"
	"fmt"

	"weave-os/router/internal/providers"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func downgradeAnthropicToolChoice(body []byte, stats *providers.RequestMutationStats) ([]byte, error) {
	const choicePath = "tool_choice"
	choice := gjson.GetBytes(body, choicePath)
	downgraded := map[string]any{"type": "auto"}
	var instruction, direction string
	switch choice.Get("type").String() {
	case "tool":
		instruction = fmt.Sprintf("Respond only by calling the `%s` tool.", choice.Get("name").String())
		direction = providers.ToolChoiceNamedToAuto
		downgraded["disable_parallel_tool_use"] = true
	case "any":
		instruction = "Respond only by calling a tool."
		direction = providers.ToolChoiceAnyToAuto
		if parallel := choice.Get("disable_parallel_tool_use"); parallel.Exists() {
			downgraded["disable_parallel_tool_use"] = json.RawMessage(parallel.Raw)
		}
	default:
		return body, nil
	}

	out, err := sjson.SetBytes(body, choicePath, downgraded)
	if err != nil {
		return nil, fmt.Errorf("downgrade tool_choice: %w", err)
	}
	out, err = appendSystemText(out, instruction)
	if err != nil {
		return nil, err
	}
	stats.Transformations = append(stats.Transformations, providers.RequestTransformation{
		Code:     providers.TransformationToolChoiceDowngraded,
		Action:   providers.TransformationRewritten,
		Severity: providers.TransformationWarn,
		Path:     choicePath,
		Reason:   direction,
	})
	return out, nil
}

func hasAnthropicFunctionTools(body []byte) bool {
	found := false
	gjson.GetBytes(body, "tools").ForEach(func(_, tool gjson.Result) bool {
		found = tool.Get("function").Exists()
		return !found
	})
	return found
}

func writeAnthropicToolChoice(jw *jsonWriter, body []byte) {
	kind, name := openAIToolChoice(body)
	parallel := gjson.GetBytes(body, "parallel_tool_calls")
	disableParallel := isJSONBool(parallel) && !parallel.Bool() && hasAnthropicFunctionTools(body)
	if disableParallel && kind == toolChoiceAbsent {
		kind = toolChoiceAuto
	}
	var choiceType string
	switch kind {
	case toolChoiceAuto:
		choiceType = "auto"
	case toolChoiceRequired:
		choiceType = "any"
	case toolChoiceNamed:
		choiceType = "tool"
	default:
		return
	}
	tw := newJSONWriter()
	tw.Obj()
	tw.Key("type")
	tw.Str(choiceType)
	if kind == toolChoiceNamed {
		tw.Key("name")
		tw.Str(name)
	}
	if disableParallel {
		tw.Key("disable_parallel_tool_use")
		tw.Bool(true)
	}
	tw.EndObj()
	jw.Key("tool_choice")
	jw.Raw(string(tw.Bytes()))
}
