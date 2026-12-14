package translate

import (
	"fmt"
	"strings"
)

const (
	maxSchemaRefNodes = 10_000
	maxSchemaRefDepth = 64
)

type schemaRefBudget struct {
	maxNodes int
	maxDepth int
	nodes    int
	exceeded bool
}

func newSchemaRefBudget() *schemaRefBudget {
	return &schemaRefBudget{maxNodes: maxSchemaRefNodes, maxDepth: maxSchemaRefDepth}
}

func (b *schemaRefBudget) visit(expanding bool, depth int) bool {
	if b.exceeded {
		return false
	}
	if !expanding {
		return true
	}
	if depth > b.maxDepth {
		b.exceeded = true
		return false
	}
	b.nodes++
	if b.nodes > b.maxNodes {
		b.exceeded = true
		return false
	}
	return true
}

func inlineSchemaDefs(node any) any {
	return inlineSchemaDefsWithBudget(node, newSchemaRefBudget())
}

func inlineSchemaDefsWithBudget(node any, budget *schemaRefBudget) any {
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
	walk := make(map[string]any, len(root))
	for k, v := range root {
		if k == "$defs" || k == "definitions" {
			continue
		}
		walk[k] = v
	}
	resolved := resolveSchemaRefs(walk, defs, map[string]struct{}{}, budget, false, 0)
	if budget.exceeded {
		return node
	}
	out, ok := resolved.(map[string]any)
	if !ok {
		return resolved
	}
	return out
}

func resolveSchemaRefs(node any, defs map[string]any, visited map[string]struct{}, budget *schemaRefBudget, expanding bool, depth int) any {
	if !budget.visit(expanding, depth) {
		return node
	}
	switch v := node.(type) {
	case map[string]any:
		return resolveSchemaRefMap(v, defs, visited, budget, expanding, depth)
	case []any:
		return resolveSchemaRefSlice(v, defs, visited, budget, expanding, depth)
	default:
		return v
	}
}

func resolveSchemaRefMap(node map[string]any, defs map[string]any, visited map[string]struct{}, budget *schemaRefBudget, expanding bool, depth int) any {
	if ref, ok := node["$ref"].(string); ok {
		name := strings.TrimPrefix(ref, "#/")
		if _, cycle := visited[name]; cycle {
			return deepCopyJSON(node)
		}
		target, ok := defs[name]
		if !ok {
			return deepCopyJSON(node)
		}
		visited[name] = struct{}{}
		out := resolveSchemaRefs(target, defs, visited, budget, true, depth+1)
		delete(visited, name)
		return out
	}
	out := make(map[string]any, len(node))
	for k, child := range node {
		out[k] = resolveSchemaRefs(child, defs, visited, budget, expanding, depth)
		if budget.exceeded {
			return out
		}
	}
	return out
}

func resolveSchemaRefSlice(node []any, defs map[string]any, visited map[string]struct{}, budget *schemaRefBudget, expanding bool, depth int) any {
	out := make([]any, len(node))
	for i, child := range node {
		out[i] = resolveSchemaRefs(child, defs, visited, budget, expanding, depth)
		if budget.exceeded {
			return out
		}
	}
	return out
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
	return resolveGeminiSchemaRefs(v, defs, map[string]struct{}{}, newSchemaRefBudget(), false, "$", 0)
}

func resolveGeminiSchemaRefs(v any, defs map[string]any, visiting map[string]struct{}, budget *schemaRefBudget, expanding bool, path string, depth int) (any, error) {
	if !budget.visit(expanding, depth) {
		return nil, fmt.Errorf("%w at %s: $ref expansion exceeds its budget", ErrGeminiSchemaIncompatible, path)
	}
	switch node := v.(type) {
	case map[string]any:
		return resolveGeminiSchemaMap(node, defs, visiting, budget, expanding, path, depth)
	case []any:
		return resolveGeminiSchemaSlice(node, defs, visiting, budget, expanding, path, depth)
	default:
		return deepCopyJSON(v), nil
	}
}

func resolveGeminiSchemaMap(node map[string]any, defs map[string]any, visiting map[string]struct{}, budget *schemaRefBudget, expanding bool, path string, depth int) (any, error) {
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
		resolved, err := resolveGeminiSchemaRefs(target, defs, visiting, budget, true, path, depth+1)
		delete(visiting, name)
		return resolved, err
	}
	out := make(map[string]any, len(node))
	for key, child := range node {
		if key == "$defs" || key == "definitions" {
			continue
		}
		resolved, err := resolveGeminiSchemaRefs(child, defs, visiting, budget, expanding, path+"."+key, depth)
		if err != nil {
			return nil, err
		}
		out[key] = resolved
	}
	return out, nil
}

func resolveGeminiSchemaSlice(node []any, defs map[string]any, visiting map[string]struct{}, budget *schemaRefBudget, expanding bool, path string, depth int) (any, error) {
	out := make([]any, len(node))
	for i, child := range node {
		resolved, err := resolveGeminiSchemaRefs(child, defs, visiting, budget, expanding, fmt.Sprintf("%s[%d]", path, i), depth)
		if err != nil {
			return nil, err
		}
		out[i] = resolved
	}
	return out, nil
}
