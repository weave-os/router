package translate

import (
	"errors"
	"fmt"
	"strings"
)

var errSchemaRefBudgetExceeded = errors.New("tool schema $ref expansion exceeded its budget")

const (
	maxSchemaRefNodes = 10000
	maxSchemaRefDepth = 64
)

type schemaRefBudget struct {
	remaining int
	exceeded  bool
}

func newSchemaRefBudget() *schemaRefBudget {
	return &schemaRefBudget{remaining: maxSchemaRefNodes}
}

func (b *schemaRefBudget) enter(depth int) bool {
	if depth > maxSchemaRefDepth {
		b.exceeded = true
		return false
	}
	return b.spend(1)
}

func (b *schemaRefBudget) spend(n int) bool {
	b.remaining -= n
	if b.remaining < 0 {
		b.exceeded = true
		return false
	}
	return true
}

func boundedDeepCopy(node any, budget *schemaRefBudget) (any, bool) {
	if !budget.spend(1) {
		return nil, false
	}
	switch v := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, c := range v {
			copied, ok := boundedDeepCopy(c, budget)
			if !ok {
				return nil, false
			}
			out[k] = copied
		}
		return out, true
	case []any:
		out := make([]any, len(v))
		for i, c := range v {
			copied, ok := boundedDeepCopy(c, budget)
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

func inlineSchemaDefs(node any) any {
	root, ok := node.(map[string]any)
	if !ok {
		return node
	}
	defs := schemaRefDefinitions(root)
	if len(defs) == 0 {
		return node
	}
	budget := newSchemaRefBudget()
	resolved, ok := resolveSchemaRefs(node, defs, map[string]struct{}{}, budget, 0).(map[string]any)
	if !ok || budget.exceeded {
		return node
	}
	delete(resolved, "$defs")
	delete(resolved, "definitions")
	return resolved
}

func resolveSchemaRefs(node any, defs map[string]any, visited map[string]struct{}, budget *schemaRefBudget, depth int) any {
	if !budget.enter(depth) {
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
			out[k] = resolveSchemaRefs(child, defs, visited, budget, depth+1)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = resolveSchemaRefs(child, defs, visited, budget, depth+1)
		}
		return out
	default:
		return v
	}
}

func resolveSchemaRef(ref string, defs map[string]any, visited map[string]struct{}, budget *schemaRefBudget, depth int) (any, bool) {
	name := strings.TrimPrefix(ref, "#/")
	if _, cycle := visited[name]; cycle {
		return nil, false
	}
	target, ok := defs[name]
	if !ok {
		return nil, false
	}
	copied, ok := boundedDeepCopy(target, budget)
	if !ok {
		return nil, false
	}
	visited[name] = struct{}{}
	out := resolveSchemaRefs(copied, defs, visited, budget, depth+1)
	delete(visited, name)
	return out, true
}

func inlineGeminiSchemaRefs(v any) (any, error) {
	root, ok := v.(map[string]any)
	if !ok {
		return v, nil
	}
	return resolveGeminiSchemaRefs(v, schemaRefDefinitions(root), map[string]struct{}{}, newSchemaRefBudget(), 0, "$")
}

func resolveGeminiSchemaRefs(v any, defs map[string]any, visiting map[string]struct{}, budget *schemaRefBudget, depth int, path string) (any, error) {
	if !budget.enter(depth) {
		return nil, fmt.Errorf("%w at %s: %v", ErrGeminiSchemaIncompatible, path, errSchemaRefBudgetExceeded)
	}
	switch node := v.(type) {
	case map[string]any:
		if ref, ok := node["$ref"].(string); ok {
			return resolveGeminiSchemaRef(ref, defs, visiting, budget, depth, path)
		}
		out := make(map[string]any, len(node))
		for key, child := range node {
			if key == "$defs" || key == "definitions" {
				continue
			}
			resolved, err := resolveGeminiSchemaRefs(child, defs, visiting, budget, depth+1, path+"."+key)
			if err != nil {
				return nil, err
			}
			out[key] = resolved
		}
		return out, nil
	case []any:
		out := make([]any, len(node))
		for i, child := range node {
			resolved, err := resolveGeminiSchemaRefs(child, defs, visiting, budget, depth+1, fmt.Sprintf("%s[%d]", path, i))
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
	copied, ok := boundedDeepCopy(target, budget)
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
