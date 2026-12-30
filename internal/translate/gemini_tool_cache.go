package translate

import (
	"encoding/json"
	"errors"
	"fmt"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/observability"
)

func geminiToolsFragmentCached(toolsRaw string) ([]byte, error) {
	return cachedToolsFragment("openai-gemini", toolsRaw, func(tools jsonpath.Result) ([]byte, error) {
		return buildGeminiToolsFragment([]byte(tools.Raw))
	})
}

func buildGeminiToolsFragment(toolsRaw []byte) ([]byte, error) {
	tools := jsonpath.ParseBytes(toolsRaw)
	if !tools.IsArray() || tools.Get("#").Int() == 0 {
		return nil, nil
	}

	declarations := make([]any, 0, int(tools.Get("#").Int()))
	budget := newRequestSchemaInlineBudget()
	var emitErr error
	tools.ForEach(func(_, t jsonpath.Result) bool {
		fn := t.Get("function")
		if !fn.Exists() {
			return true
		}
		name := fn.Get("name").String()
		if name == "" {
			return true
		}
		declaration := map[string]any{"name": name}
		if desc := fn.Get("description"); desc.Exists() {
			declaration["description"] = desc.String()
		}
		if params := fn.Get("parameters"); params.Exists() {
			var schema any
			if err := json.Unmarshal([]byte(params.Raw), &schema); err != nil {
				emitErr = fmt.Errorf("function %q parameters: invalid JSON: %w", name, err)
				return false
			}
			clean, err := budget.geminiParameters(schema, name)
			if errors.Is(err, ErrSchemaInlineBudgetExceeded) {
				emitErr = err
				return false
			}
			if err != nil {
				observability.Get().Warn("Gemini tool schema is unrepresentable — emitting declaration without parameters", "tool_name", name, "err", err)
			} else {
				declaration["parameters"] = clean
			}
		}
		declarations = append(declarations, declaration)
		return true
	})
	if emitErr != nil {
		return nil, emitErr
	}
	deduped, err := dedupeGeminiDeclarations(declarations)
	if err != nil {
		return nil, err
	}
	if len(deduped) == 0 {
		return nil, nil
	}
	fragment, err := json.Marshal([]any{map[string]any{"functionDeclarations": deduped}})
	if err != nil {
		return nil, fmt.Errorf("marshal function declarations: %w", err)
	}
	return fragment, nil
}

func writeGeminiToolsFromAnthropic(jw *jsonWriter, body []byte) error {
	tools := jsonpath.GetBytes(body, "tools")
	if !tools.Exists() || !tools.IsArray() || tools.Get("#").Int() == 0 {
		return nil
	}
	fragment, err := cachedToolsFragment("anthropic-gemini", tools.Raw, buildGeminiToolsFragmentFromAnthropic)
	if err != nil {
		return err
	}
	if len(fragment) == 0 {
		return nil
	}
	jw.Key("tools")
	jw.RawBytes(fragment)
	return nil
}

func buildGeminiToolsFragmentFromAnthropic(tools jsonpath.Result) ([]byte, error) {
	declarations := make([]any, 0, int(tools.Get("#").Int()))
	budget := newRequestSchemaInlineBudget()
	var emitErr error
	tools.ForEach(func(_, t jsonpath.Result) bool {
		name := t.Get("name").String()
		if name == "" {
			return true
		}
		declaration := map[string]any{"name": name}
		if desc := t.Get("description"); desc.Exists() {
			declaration["description"] = desc.String()
		}
		if params := t.Get("input_schema"); params.Exists() {
			var schema any
			if err := json.Unmarshal([]byte(params.Raw), &schema); err != nil {
				emitErr = fmt.Errorf("function %q input_schema: invalid JSON: %w", name, err)
				return false
			}
			clean, err := budget.geminiParameters(schema, name)
			if errors.Is(err, ErrSchemaInlineBudgetExceeded) {
				emitErr = err
				return false
			}
			if err != nil {
				observability.Get().Warn("Gemini tool schema is unrepresentable — emitting declaration without parameters", "tool_name", name, "err", err)
			} else {
				declaration["parameters"] = clean
			}
		}
		declarations = append(declarations, declaration)
		return true
	})
	if emitErr != nil {
		return nil, emitErr
	}
	var err error
	declarations, err = dedupeGeminiDeclarations(declarations)
	if err != nil {
		return nil, err
	}
	if len(declarations) == 0 {
		return nil, nil
	}
	jw := newJSONWriter()
	jw.Arr()
	jw.Obj()
	jw.Key("functionDeclarations")
	jw.Arr()
	for _, declaration := range declarations {
		encoded, err := json.Marshal(declaration)
		if err != nil {
			return nil, fmt.Errorf("marshal function declaration: %w", err)
		}
		jw.RawBytes(encoded)
	}
	jw.EndArr()
	jw.EndObj()
	jw.EndArr()
	return jw.Bytes(), nil
}

func (b *schemaInlineBudget) geminiParameters(params any, name string) (any, error) {
	clean, err := sanitizeSchemaForGeminiWithBudget(params, b.forTool())
	if errors.Is(err, ErrSchemaInlineBudgetExceeded) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("function %q parameters: %w", name, err)
	}
	return clean, nil
}
