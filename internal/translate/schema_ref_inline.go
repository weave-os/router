package translate

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

const (
	maxSchemaInlineNodes = 250_000
	maxSchemaInlineBytes = 8 << 20
	maxSchemaInlineDepth = 256
)

type schemaInlineBudget struct {
	nodes int
	bytes int
}

func (b *schemaInlineBudget) spend(nodes, bytes int) bool {
	b.nodes += nodes
	b.bytes += bytes
	return b.nodes <= maxSchemaInlineNodes && b.bytes <= maxSchemaInlineBytes
}

func (b *schemaInlineBudget) copyWithin(node any, depth int) (any, bool) {
	if depth > maxSchemaInlineDepth || !b.spend(1, 0) {
		return nil, false
	}
	return b.copyReserved(node, depth)
}

func (b *schemaInlineBudget) copyReserved(node any, depth int) (any, bool) {
	switch v := node.(type) {
	case map[string]any:
		if (depth == maxSchemaInlineDepth && len(v) > 0) || !b.spend(len(v), 0) {
			return nil, false
		}
		out := make(map[string]any, len(v))
		for _, key := range slices.Sorted(maps.Keys(v)) {
			if !b.spend(0, len(key)) {
				return nil, false
			}
			copied, ok := b.copyReserved(v[key], depth+1)
			if !ok {
				return nil, false
			}
			out[key] = copied
		}
		return out, true
	case []any:
		if (depth == maxSchemaInlineDepth && len(v) > 0) || !b.spend(len(v), 0) {
			return nil, false
		}
		out := make([]any, len(v))
		for i, child := range v {
			copied, ok := b.copyReserved(child, depth+1)
			if !ok {
				return nil, false
			}
			out[i] = copied
		}
		return out, true
	case string:
		return v, b.spend(0, len(v))
	default:
		return v, true
	}
}

type schemaRefInliner struct {
	defs    map[string]any
	visited map[string]struct{}
	budget  *schemaInlineBudget
}

func newSchemaRefInliner(root map[string]any, budget *schemaInlineBudget) *schemaRefInliner {
	defs := map[string]any{}
	for _, key := range []string{"$defs", "definitions"} {
		if definitions, ok := root[key].(map[string]any); ok {
			for name, value := range definitions {
				defs[key+"/"+name] = value
			}
		}
	}
	return &schemaRefInliner{defs: defs, visited: map[string]struct{}{}, budget: budget}
}

func inlineSchemaDefs(node any, budget *schemaInlineBudget) any {
	root, ok := node.(map[string]any)
	if !ok {
		return node
	}
	inliner := newSchemaRefInliner(root, budget)
	if len(inliner.defs) == 0 {
		return node
	}
	body := maps.Clone(root)
	delete(body, "$defs")
	delete(body, "definitions")
	inlined, ok := inliner.resolve(body, 0)
	if !ok {
		return node
	}
	resolved, _ := inlined.(map[string]any)
	delete(resolved, "$defs")
	delete(resolved, "definitions")
	return resolved
}

func (r *schemaRefInliner) resolve(node any, depth int) (any, bool) {
	switch v := node.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok {
			return r.resolveRef(v, ref, depth)
		}
		out := make(map[string]any, len(v))
		for _, key := range slices.Sorted(maps.Keys(v)) {
			resolved, ok := r.resolve(v[key], depth+1)
			if !ok {
				return nil, false
			}
			out[key] = resolved
		}
		return out, true
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			resolved, ok := r.resolve(child, depth+1)
			if !ok {
				return nil, false
			}
			out[i] = resolved
		}
		return out, true
	default:
		return v, true
	}
}

func (r *schemaRefInliner) resolveRef(node map[string]any, ref string, depth int) (any, bool) {
	name := strings.TrimPrefix(ref, "#/")
	if _, cycle := r.visited[name]; cycle {
		return node, true
	}
	target, ok := r.defs[name]
	if !ok {
		return node, true
	}
	copied, ok := r.budget.copyWithin(target, depth)
	if !ok {
		return nil, false
	}
	r.visited[name] = struct{}{}
	defer delete(r.visited, name)
	return r.resolve(copied, depth)
}

func inlineGeminiSchemaRefs(v any, budget *schemaInlineBudget) (any, error) {
	root, ok := v.(map[string]any)
	if !ok {
		return v, nil
	}
	return newSchemaRefInliner(root, budget).resolveGemini(v, nil, 0)
}

type schemaPath struct {
	parent *schemaPath
	key    string
	index  int
}

func (p *schemaPath) child(key string) *schemaPath {
	return &schemaPath{parent: p, key: key, index: -1}
}

func (p *schemaPath) item(index int) *schemaPath {
	return &schemaPath{parent: p, index: index}
}

func (p *schemaPath) String() string {
	var segments []string
	for at := p; at != nil; at = at.parent {
		if at.index >= 0 {
			segments = append(segments, "["+strconv.Itoa(at.index)+"]")
		} else {
			segments = append(segments, "."+at.key)
		}
	}
	slices.Reverse(segments)
	return "$" + strings.Join(segments, "")
}

func (r *schemaRefInliner) resolveGemini(v any, path *schemaPath, depth int) (any, error) {
	switch node := v.(type) {
	case map[string]any:
		if ref, ok := node["$ref"].(string); ok {
			return r.resolveGeminiRef(ref, path, depth)
		}
		out := make(map[string]any, len(node))
		for _, key := range slices.Sorted(maps.Keys(node)) {
			if key == "$defs" || key == "definitions" {
				continue
			}
			resolved, err := r.resolveGemini(node[key], path.child(key), depth+1)
			if err != nil {
				return nil, err
			}
			out[key] = resolved
		}
		return out, nil
	case []any:
		out := make([]any, len(node))
		for i, child := range node {
			resolved, err := r.resolveGemini(child, path.item(i), depth+1)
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

func (r *schemaRefInliner) resolveGeminiRef(ref string, path *schemaPath, depth int) (any, error) {
	name := strings.TrimPrefix(ref, "#/")
	target, exists := r.defs[name]
	if !exists {
		return nil, fmt.Errorf("%w at %s: unresolved reference %q", ErrGeminiSchemaIncompatible, path.String(), ref)
	}
	if _, cycle := r.visited[name]; cycle {
		return nil, fmt.Errorf("%w at %s: cyclic reference %q", ErrGeminiSchemaIncompatible, path.String(), ref)
	}
	copied, ok := r.budget.copyWithin(target, depth)
	if !ok {
		return nil, fmt.Errorf("%w at %s: inlining %q exceeds the schema inlining limits", ErrGeminiSchemaIncompatible, path.String(), ref)
	}
	r.visited[name] = struct{}{}
	defer delete(r.visited, name)
	return r.resolveGemini(copied, path, depth)
}
