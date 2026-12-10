package translate

import (
	"fmt"
	"strings"
)

const (
	schemaRefMaxNodes = 10000
	schemaRefMaxDepth = 64
)

type schemaRefBudget struct {
	remaining int
	exceeded  bool
}

func newSchemaRefBudget() *schemaRefBudget {
	return &schemaRefBudget{remaining: schemaRefMaxNodes}
}

func (b *schemaRefBudget) spend(n int) bool {
	if b.exceeded || n > b.remaining {
		b.exceeded = true
		return false
	}
	b.remaining -= n
	return true
}

func (b *schemaRefBudget) affordable(want int) int {
	if want > b.remaining {
		return b.remaining
	}
	return want
}

func (b *schemaRefBudget) copyTarget(node any, depth int) any {
	if b.exceeded || depth > schemaRefMaxDepth {
		b.exceeded = true
		return nil
	}
	switch v := node.(type) {
	case map[string]any:
		out := make(map[string]any, b.affordable(len(v)))
		for k, c := range v {
			if !b.spend(1) {
				return nil
			}
			out[k] = b.copyTarget(c, depth+1)
			if b.exceeded {
				return nil
			}
		}
		return out
	case []any:
		out := make([]any, b.affordable(len(v)))
		for i, c := range v {
			if !b.spend(1) {
				return nil
			}
			out[i] = b.copyTarget(c, depth+1)
			if b.exceeded {
				return nil
			}
		}
		return out
	default:
		if !b.spend(1) {
			return nil
		}
		return node
	}
}

func inlineSchemaDefs(node any, budget *schemaRefBudget) any {
	budget.exceeded = false
	root, ok := node.(map[string]any)
	if !ok {
		return node
	}
	defs := map[string]any{}
	for _, key := range []string{"$defs", "definitions"} {
		d, ok := root[key].(map[string]any)
		if !ok {
			continue
		}
		for name, v := range d {
			defs[key+"/"+name] = v
		}
	}
	if len(defs) == 0 {
		return node
	}
	resolved, ok := resolveSchemaRefs(node, defs, map[string]struct{}{}, budget).(map[string]any)
	if !ok || budget.exceeded {
		return node
	}
	delete(resolved, "$defs")
	delete(resolved, "definitions")
	return resolved
}

func resolveSchemaRefs(node any, defs map[string]any, visited map[string]struct{}, budget *schemaRefBudget) any {
	switch v := node.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok {
			name := strings.TrimPrefix(ref, "#/")
			if _, cycle := visited[name]; cycle {
				return v
			}
			target, ok := defs[name]
			if !ok {
				return v
			}
			visited[name] = struct{}{}
			out := resolveSchemaRefs(budget.copyTarget(target, 0), defs, visited, budget)
			delete(visited, name)
			return out
		}
		out := make(map[string]any, len(v))
		for k, child := range v {
			out[k] = resolveSchemaRefs(child, defs, visited, budget)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = resolveSchemaRefs(child, defs, visited, budget)
		}
		return out
	default:
		return v
	}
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

func inlineGeminiSchemaRefs(v any, budget *schemaRefBudget) (any, error) {
	budget.exceeded = false
	root, ok := v.(map[string]any)
	if !ok {
		return v, nil
	}
	defs := make(map[string]any)
	for _, key := range []string{"$defs", "definitions"} {
		if definitions, ok := root[key].(map[string]any); ok {
			for name, value := range definitions {
				defs[key+"/"+name] = value
			}
		}
	}
	resolved, err := resolveGeminiSchemaRefs(v, defs, map[string]struct{}{}, "$", budget)
	if err != nil {
		return nil, err
	}
	if budget.exceeded {
		return nil, ErrGeminiSchemaIncompatible
	}
	return resolved, nil
}

func resolveGeminiSchemaRefs(v any, defs map[string]any, visiting map[string]struct{}, path string, budget *schemaRefBudget) (any, error) {
	switch node := v.(type) {
	case map[string]any:
		if ref, ok := node["$ref"].(string); ok {
			name := strings.TrimPrefix(ref, "#/")
			target, exists := defs[name]
			if !exists {
				return nil, fmt.Errorf("%w at %s: unresolved reference %q", ErrGeminiSchemaIncompatible, path, ref)
			}
			if _, cycle := visiting[name]; cycle {
				return nil, fmt.Errorf("%w at %s: cyclic reference %q", ErrGeminiSchemaIncompatible, path, ref)
			}
			visiting[name] = struct{}{}
			resolved, err := resolveGeminiSchemaRefs(budget.copyTarget(target, 0), defs, visiting, path, budget)
			delete(visiting, name)
			return resolved, err
		}
		out := make(map[string]any, len(node))
		for key, child := range node {
			if key == "$defs" || key == "definitions" {
				continue
			}
			resolved, err := resolveGeminiSchemaRefs(child, defs, visiting, path+"."+key, budget)
			if err != nil {
				return nil, err
			}
			out[key] = resolved
		}
		return out, nil
	case []any:
		out := make([]any, len(node))
		for i, child := range node {
			resolved, err := resolveGeminiSchemaRefs(child, defs, visiting, fmt.Sprintf("%s[%d]", path, i), budget)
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
