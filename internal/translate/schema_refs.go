package translate

import (
	"fmt"
	"strings"
)

const (
	maxSchemaRefNodes = 10000
	maxSchemaRefDepth = 64
)

type schemaRefBudget struct {
	nodes    int
	exceeded bool
}

func (b *schemaRefBudget) visit(depth int) bool {
	if b.exceeded || depth > maxSchemaRefDepth || b.nodes >= maxSchemaRefNodes {
		b.exceeded = true
		return false
	}
	b.nodes++
	return true
}

func copyJSONBounded(node any, depth int, budget *schemaRefBudget) any {
	if !budget.visit(depth) {
		return node
	}
	switch v := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, c := range v {
			out[k] = copyJSONBounded(c, depth+1, budget)
			if budget.exceeded {
				return node
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, c := range v {
			out[i] = copyJSONBounded(c, depth+1, budget)
			if budget.exceeded {
				return node
			}
		}
		return out
	default:
		return v
	}
}

func inlineSchemaDefs(node any) any {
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
	budget := &schemaRefBudget{}
	resolved, ok := resolveSchemaRefs(node, defs, map[string]struct{}{}, 0, budget).(map[string]any)
	if budget.exceeded || !ok {
		return node
	}
	delete(resolved, "$defs")
	delete(resolved, "definitions")
	return resolved
}

func resolveOpenAISingleRef(v map[string]any, ref string, defs map[string]any, visited map[string]struct{}, depth int, budget *schemaRefBudget) any {
	name := strings.TrimPrefix(ref, "#/")
	if _, cycle := visited[name]; cycle {
		return copyJSONBounded(v, depth+1, budget)
	}
	target, ok := defs[name]
	if !ok {
		return copyJSONBounded(v, depth+1, budget)
	}
	visited[name] = struct{}{}
	out := resolveSchemaRefs(target, defs, visited, depth+1, budget)
	delete(visited, name)
	return out
}

func resolveSchemaRefs(node any, defs map[string]any, visited map[string]struct{}, depth int, budget *schemaRefBudget) any {
	if !budget.visit(depth) {
		return node
	}
	switch v := node.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok {
			return resolveOpenAISingleRef(v, ref, defs, visited, depth, budget)
		}
		out := make(map[string]any, len(v))
		for k, child := range v {
			if depth == 0 && (k == "$defs" || k == "definitions") {
				continue
			}
			out[k] = resolveSchemaRefs(child, defs, visited, depth+1, budget)
			if budget.exceeded {
				return node
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = resolveSchemaRefs(child, defs, visited, depth+1, budget)
			if budget.exceeded {
				return node
			}
		}
		return out
	default:
		return v
	}
}

func inlineGeminiSchemaRefs(v any) (any, error) {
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
	return resolveGeminiSchemaRefs(v, defs, map[string]struct{}{}, "$", 0, &schemaRefBudget{})
}

func resolveGeminiSingleRef(ref string, defs map[string]any, visiting map[string]struct{}, path string, depth int, budget *schemaRefBudget) (any, error) {
	name := strings.TrimPrefix(ref, "#/")
	target, exists := defs[name]
	if !exists {
		return nil, fmt.Errorf("%w at %s: unresolved reference %q", ErrGeminiSchemaIncompatible, path, ref)
	}
	if _, cycle := visiting[name]; cycle {
		return nil, fmt.Errorf("%w at %s: cyclic reference %q", ErrGeminiSchemaIncompatible, path, ref)
	}
	visiting[name] = struct{}{}
	resolved, err := resolveGeminiSchemaRefs(target, defs, visiting, path, depth+1, budget)
	delete(visiting, name)
	return resolved, err
}

func resolveGeminiSchemaRefs(v any, defs map[string]any, visiting map[string]struct{}, path string, depth int, budget *schemaRefBudget) (any, error) {
	if len(defs) > 0 && !budget.visit(depth) {
		return nil, fmt.Errorf("%w at %s: schema reference expansion exceeds limit", ErrGeminiSchemaIncompatible, path)
	}
	switch node := v.(type) {
	case map[string]any:
		if ref, ok := node["$ref"].(string); ok {
			return resolveGeminiSingleRef(ref, defs, visiting, path, depth, budget)
		}
		out := make(map[string]any, len(node))
		for key, child := range node {
			if key == "$defs" || key == "definitions" {
				continue
			}
			resolved, err := resolveGeminiSchemaRefs(child, defs, visiting, path+"."+key, depth+1, budget)
			if err != nil {
				return nil, err
			}
			out[key] = resolved
		}
		return out, nil
	case []any:
		out := make([]any, len(node))
		for i, child := range node {
			resolved, err := resolveGeminiSchemaRefs(child, defs, visiting, fmt.Sprintf("%s[%d]", path, i), depth+1, budget)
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
