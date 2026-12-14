package translate

import (
	"errors"
	"fmt"
	"strings"
)

const (
	maxInlinedSchemaNodes        = 10_000
	maxInlinedSchemaBytes        = 4 << 20
	maxInlinedRequestSchemaNodes = 100_000
	maxInlinedRequestSchemaBytes = 8 << 20
)

var ErrSchemaInlineBudgetExceeded = errors.New("tool schemas exceed $ref expansion budget")

type schemaInlineBudget struct {
	request        *schemaInlineBudget
	remainingNodes int
	remainingBytes int
}

func newSchemaInlineBudget() *schemaInlineBudget {
	return &schemaInlineBudget{
		remainingNodes: maxInlinedSchemaNodes,
		remainingBytes: maxInlinedSchemaBytes,
	}
}

func newRequestSchemaInlineBudget() *schemaInlineBudget {
	return &schemaInlineBudget{
		remainingNodes: maxInlinedRequestSchemaNodes,
		remainingBytes: maxInlinedRequestSchemaBytes,
	}
}

func (b *schemaInlineBudget) forTool() *schemaInlineBudget {
	tool := newSchemaInlineBudget()
	tool.request = b
	return tool
}

func (b *schemaInlineBudget) chargeString(s string) bool {
	n := len(s) + 3
	if n > b.remainingBytes {
		return false
	}
	for _, r := range s {
		switch r {
		case '"', '\\', '\b', '\f', '\n', '\r', '\t':
			n++
		case '\u2028', '\u2029':
			n += 3
		case '<', '>', '&':
			n += 5
		default:
			if r < 0x20 {
				n += 5
			}
		}
	}
	return b.chargeBytes(n)
}

func (b *schemaInlineBudget) chargeNode(node any) bool {
	if b.remainingNodes <= 0 {
		return false
	}
	if b.request != nil {
		if b.request.remainingNodes <= 0 {
			return false
		}
		b.request.remainingNodes--
	}
	b.remainingNodes--
	if s, ok := node.(string); ok {
		return b.chargeString(s)
	}
	if _, ok := node.(float64); ok {
		return b.chargeBytes(32)
	}
	return b.chargeBytes(8)
}

func (b *schemaInlineBudget) chargeBytes(n int) bool {
	if n > b.remainingBytes {
		b.remainingBytes = 0
		return false
	}
	if b.request != nil && !b.request.chargeBytes(n) {
		return false
	}
	b.remainingBytes -= n
	return true
}

func inlineSchemaDefsWithBudget(node any, budget *schemaInlineBudget) (any, error) {
	root, ok := node.(map[string]any)
	if !ok {
		return node, nil
	}
	defs := collectSchemaDefs(root)
	if len(defs) == 0 {
		return node, nil
	}
	if _, hasRootRef := root["$ref"].(string); hasRootRef {
		return inlineRootSchemaRef(root, defs, budget)
	}
	if !budget.chargeNode(root) {
		return node, ErrSchemaInlineBudgetExceeded
	}
	out := make(map[string]any, len(root))
	for k, child := range root {
		if k == "$defs" || k == "definitions" {
			continue
		}
		if !budget.chargeString(k) {
			return node, ErrSchemaInlineBudgetExceeded
		}
		resolved, err := resolveSchemaRefs(child, defs, map[string]struct{}{}, budget)
		if err != nil {
			return node, err
		}
		out[k] = resolved
	}
	return out, nil
}

func collectSchemaDefs(root map[string]any) map[string]any {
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
	return defs
}

func inlineRootSchemaRef(root map[string]any, defs map[string]any, budget *schemaInlineBudget) (any, error) {
	resolved, err := resolveSchemaRefs(root, defs, map[string]struct{}{}, budget)
	if err != nil {
		return root, err
	}
	if resolvedMap, ok := resolved.(map[string]any); ok {
		delete(resolvedMap, "$defs")
		delete(resolvedMap, "definitions")
		return resolvedMap, nil
	}
	return resolved, nil
}

func resolveSchemaRefs(node any, defs map[string]any, visited map[string]struct{}, budget *schemaInlineBudget) (any, error) {
	if !budget.chargeNode(node) {
		return nil, ErrSchemaInlineBudgetExceeded
	}
	switch v := node.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok {
			return resolveOpenAISchemaRef(v, ref, defs, visited, budget)
		}
		out := make(map[string]any, len(v))
		for k, child := range v {
			if !budget.chargeString(k) {
				return nil, ErrSchemaInlineBudgetExceeded
			}
			resolved, err := resolveSchemaRefs(child, defs, visited, budget)
			if err != nil {
				return nil, err
			}
			out[k] = resolved
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			resolved, err := resolveSchemaRefs(child, defs, visited, budget)
			if err != nil {
				return nil, err
			}
			out[i] = resolved
		}
		return out, nil
	default:
		return v, nil
	}
}

func resolveOpenAISchemaRef(v map[string]any, ref string, defs map[string]any, visited map[string]struct{}, budget *schemaInlineBudget) (any, error) {
	name := strings.TrimPrefix(ref, "#/")
	if _, cycle := visited[name]; cycle {
		return copyJSONWithBudget(v, budget)
	}
	target, ok := defs[name]
	if !ok {
		return copyJSONWithBudget(v, budget)
	}
	visited[name] = struct{}{}
	out, err := resolveSchemaRefs(target, defs, visited, budget)
	delete(visited, name)
	return out, err
}

func copyJSONWithBudget(node any, budget *schemaInlineBudget) (any, error) {
	if !budget.chargeNode(node) {
		return nil, ErrSchemaInlineBudgetExceeded
	}
	switch v := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, c := range v {
			if !budget.chargeString(k) {
				return nil, ErrSchemaInlineBudgetExceeded
			}
			copied, err := copyJSONWithBudget(c, budget)
			if err != nil {
				return nil, err
			}
			out[k] = copied
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, c := range v {
			copied, err := copyJSONWithBudget(c, budget)
			if err != nil {
				return nil, err
			}
			out[i] = copied
		}
		return out, nil
	default:
		return v, nil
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

func inlineGeminiSchemaRefs(v any, budget *schemaInlineBudget) (any, error) {
	root, ok := v.(map[string]any)
	if !ok {
		return v, nil
	}
	defs := collectSchemaDefs(root)
	return resolveGeminiSchemaRefs(v, defs, map[string]struct{}{}, "$", budget)
}

func resolveGeminiSchemaRefs(v any, defs map[string]any, visiting map[string]struct{}, path string, budget *schemaInlineBudget) (any, error) {
	if !budget.chargeNode(v) {
		return nil, fmt.Errorf("%w: %w", ErrGeminiSchemaIncompatible, ErrSchemaInlineBudgetExceeded)
	}
	switch node := v.(type) {
	case map[string]any:
		if ref, ok := node["$ref"].(string); ok {
			return resolveGeminiSchemaRef(ref, defs, visiting, path, budget)
		}
		return resolveGeminiSchemaObject(node, defs, visiting, path, budget)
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
		return v, nil
	}
}

func resolveGeminiSchemaRef(ref string, defs map[string]any, visiting map[string]struct{}, path string, budget *schemaInlineBudget) (any, error) {
	name := strings.TrimPrefix(ref, "#/")
	target, exists := defs[name]
	if !exists {
		return nil, fmt.Errorf("%w at %s: unresolved reference %q", ErrGeminiSchemaIncompatible, path, ref)
	}
	if _, cycle := visiting[name]; cycle {
		return nil, fmt.Errorf("%w at %s: cyclic reference %q", ErrGeminiSchemaIncompatible, path, ref)
	}
	visiting[name] = struct{}{}
	resolved, err := resolveGeminiSchemaRefs(target, defs, visiting, path, budget)
	delete(visiting, name)
	return resolved, err
}

func resolveGeminiSchemaObject(node map[string]any, defs map[string]any, visiting map[string]struct{}, path string, budget *schemaInlineBudget) (any, error) {
	out := make(map[string]any, len(node))
	for key, child := range node {
		if key == "$defs" || key == "definitions" {
			continue
		}
		if !budget.chargeString(key) {
			return nil, fmt.Errorf("%w: %w", ErrGeminiSchemaIncompatible, ErrSchemaInlineBudgetExceeded)
		}
		resolved, err := resolveGeminiSchemaRefs(child, defs, visiting, path+"."+key, budget)
		if err != nil {
			return nil, err
		}
		out[key] = resolved
	}
	return out, nil
}
