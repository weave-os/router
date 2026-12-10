package translate

import (
	"errors"
	"fmt"
	"strings"
)

var errSchemaRefBudgetExceeded = errors.New("tool schema $ref expansion exceeded its budget")

const (
	maxSchemaRefNodes = 100000
	maxSchemaRefDepth = 64
)

type schemaRefBudget struct {
	remaining int
	exceeded  bool
}

func newSchemaRefBudget() *schemaRefBudget {
	return &schemaRefBudget{remaining: maxSchemaRefNodes}
}

func (b *schemaRefBudget) spend(n int) bool {
	if n > b.remaining {
		b.exceeded = true
		return false
	}
	b.remaining -= n
	return true
}

func (b *schemaRefBudget) afford(n int) bool {
	if n > b.remaining {
		b.exceeded = true
		return false
	}
	return true
}

func copyWithinBudget(node any, budget *schemaRefBudget, depth int) (any, bool) {
	if depth > maxSchemaRefDepth || !budget.spend(1) {
		return nil, false
	}
	switch v := node.(type) {
	case map[string]any:
		if !budget.afford(len(v)) {
			return nil, false
		}
		out := make(map[string]any, len(v))
		for k, c := range v {
			copied, ok := copyWithinBudget(c, budget, depth+1)
			if !ok {
				return nil, false
			}
			out[k] = copied
		}
		return out, true
	case []any:
		if !budget.afford(len(v)) {
			return nil, false
		}
		out := make([]any, len(v))
		for i, c := range v {
			copied, ok := copyWithinBudget(c, budget, depth+1)
			if !ok {
				return nil, false
			}
			out[i] = copied
		}
		return out, true
	default:
		return v, true
	}
}

func schemaRefDefinitions(root map[string]any) map[string]any {
	var defs map[string]any
	for _, key := range []string{"$defs", "definitions"} {
		group, ok := root[key].(map[string]any)
		if !ok {
			continue
		}
		if defs == nil {
			defs = make(map[string]any, len(group))
		}
		for name, value := range group {
			defs[key+"/"+name] = value
		}
	}
	return defs
}

func schemaBody(root map[string]any) map[string]any {
	body := make(map[string]any, len(root))
	for key, child := range root {
		if key == "$defs" || key == "definitions" {
			continue
		}
		body[key] = child
	}
	return body
}

func inlineSchemaDefs(node any) any {
	return inlineSchemaDefsBudget(node, newSchemaRefBudget())
}

func inlineOpenAIToolParams(params any, budget *schemaRefBudget) any {
	resolved := inlineSchemaDefsBudget(params, budget)
	if resolved != nil && schemaContainsDefinitionsOrRefs(resolved) {
		return nil
	}
	return resolved
}

func inlineSchemaDefsBudget(node any, budget *schemaRefBudget) any {
	root, ok := node.(map[string]any)
	if !ok {
		return node
	}
	defs := schemaRefDefinitions(root)
	if len(defs) == 0 {
		return schemaBody(root)
	}
	resolved, ok := resolveSchemaRefs(schemaBody(root), defs, map[string]struct{}{}, budget, 0).(map[string]any)
	if !ok || budget.exceeded {
		return node
	}
	return resolved
}

func resolveSchemaRefs(node any, defs map[string]any, visited map[string]struct{}, budget *schemaRefBudget, depth int) any {
	if budget.exceeded {
		return node
	}
	switch v := node.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok {
			if out, ok := resolveSchemaRef(ref, defs, visited, budget, depth); ok {
				return out
			}
			return v
		}
		out := make(map[string]any, len(v))
		for k, child := range v {
			out[k] = resolveSchemaRefs(child, defs, visited, budget, depth)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = resolveSchemaRefs(child, defs, visited, budget, depth)
		}
		return out
	default:
		return v
	}
}

func resolveSchemaRef(ref string, defs map[string]any, visited map[string]struct{}, budget *schemaRefBudget, depth int) (any, bool) {
	if depth >= maxSchemaRefDepth {
		budget.exceeded = true
		return nil, false
	}
	name := strings.TrimPrefix(ref, "#/")
	if _, cycle := visited[name]; cycle {
		return nil, false
	}
	target, ok := defs[name]
	if !ok {
		return nil, false
	}
	copied, ok := copyWithinBudget(target, budget, 0)
	if !ok {
		return nil, false
	}
	visited[name] = struct{}{}
	out := resolveSchemaRefs(copied, defs, visited, budget, depth+1)
	delete(visited, name)
	return out, true
}

func inlineGeminiSchemaRefs(v any) (any, error) {
	return inlineGeminiSchemaRefsBudget(v, newSchemaRefBudget())
}

func inlineGeminiSchemaRefsBudget(v any, budget *schemaRefBudget) (any, error) {
	root, ok := v.(map[string]any)
	if !ok {
		return v, nil
	}
	return resolveGeminiSchemaRefs(schemaBody(root), schemaRefDefinitions(root), map[string]struct{}{}, budget, 0, "$")
}

func resolveGeminiSchemaRefs(v any, defs map[string]any, visiting map[string]struct{}, budget *schemaRefBudget, depth int, path string) (any, error) {
	switch node := v.(type) {
	case map[string]any:
		if ref, ok := node["$ref"].(string); ok {
			return resolveGeminiSchemaRef(ref, defs, visiting, budget, depth, path)
		}
		out := make(map[string]any, len(node))
		for key, child := range node {
			resolved, err := resolveGeminiSchemaRefs(child, defs, visiting, budget, depth, path+"."+key)
			if err != nil {
				return nil, err
			}
			out[key] = resolved
		}
		return out, nil
	case []any:
		out := make([]any, len(node))
		for i, child := range node {
			resolved, err := resolveGeminiSchemaRefs(child, defs, visiting, budget, depth, fmt.Sprintf("%s[%d]", path, i))
			if err != nil {
				return nil, err
			}
			out[i] = resolved
		}
		return out, nil
	default:
		return deepCopyJSON(v), nil
	}
}

func resolveGeminiSchemaRef(ref string, defs map[string]any, visiting map[string]struct{}, budget *schemaRefBudget, depth int, path string) (any, error) {
	name := strings.TrimPrefix(ref, "#/")
	target, exists := defs[name]
	if !exists {
		return nil, fmt.Errorf("%w at %s: unresolved reference %q", ErrGeminiSchemaIncompatible, path, ref)
	}
	if _, cycle := visiting[name]; cycle {
		return nil, fmt.Errorf("%w at %s: cyclic reference %q", ErrGeminiSchemaIncompatible, path, ref)
	}
	if depth >= maxSchemaRefDepth {
		return nil, fmt.Errorf("%w at %s: %v", ErrGeminiSchemaIncompatible, path, errSchemaRefBudgetExceeded)
	}
	copied, ok := copyWithinBudget(target, budget, 0)
	if !ok {
		return nil, fmt.Errorf("%w at %s: %v", ErrGeminiSchemaIncompatible, path, errSchemaRefBudgetExceeded)
	}
	visiting[name] = struct{}{}
	resolved, err := resolveGeminiSchemaRefs(copied, defs, visiting, budget, depth+1, path)
	delete(visiting, name)
	return resolved, err
}

func deepCopyJSON(node any) any {
	switch v := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, c := range v {
			out[k] = deepCopyJSON(c)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, c := range v {
			out[i] = deepCopyJSON(c)
		}
		return out
	default:
		return v
	}
}
