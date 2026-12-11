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

func (b *schemaInlineBudget) reserveChildren(children, depth int) bool {
	return (depth < maxSchemaInlineDepth || children == 0) && b.spend(children, 0)
}

func (b *schemaInlineBudget) copyWithin(node any, at schemaPosition, depth int) (any, bool) {
	if depth > maxSchemaInlineDepth || !b.spend(1, 0) {
		return nil, false
	}
	return b.copyReserved(node, at, depth)
}

func (b *schemaInlineBudget) copyReserved(node any, at schemaPosition, depth int) (any, bool) {
	switch v := node.(type) {
	case map[string]any:
		width := at.keptWidth(v)
		if !b.reserveChildren(width, depth) {
			return nil, false
		}
		out := make(map[string]any, width)
		for _, key := range at.keptKeys(v) {
			if !b.spend(0, len(key)) {
				return nil, false
			}
			copied, ok := b.copyReserved(v[key], at.child(key), depth+1)
			if !ok {
				return nil, false
			}
			out[key] = copied
		}
		return out, true
	case []any:
		if !b.reserveChildren(len(v), depth) {
			return nil, false
		}
		out := make([]any, len(v))
		for i, child := range v {
			copied, ok := b.copyReserved(child, at, depth+1)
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

type schemaPosition uint8

const (
	atKeywords schemaPosition = iota
	atSubschemaNames
	atInstanceData
)

var (
	subschemaNameKeywords = map[string]bool{"properties": true, "patternProperties": true, "dependentSchemas": true, "dependencies": true, "$defs": true, "definitions": true}
	instanceDataKeywords  = map[string]bool{"const": true, "default": true, "enum": true, "example": true, "examples": true}
)

func (p schemaPosition) child(key string) schemaPosition {
	switch {
	case p == atSubschemaNames:
		return atKeywords
	case p == atInstanceData || instanceDataKeywords[key]:
		return atInstanceData
	case subschemaNameKeywords[key]:
		return atSubschemaNames
	default:
		return atKeywords
	}
}

func (p schemaPosition) isDefinitionCatalog(key string) bool {
	return p == atKeywords && (key == "$defs" || key == "definitions")
}

func (p schemaPosition) keptWidth(m map[string]any) int {
	width := len(m)
	for _, key := range []string{"$defs", "definitions"} {
		if _, ok := m[key]; ok && p.isDefinitionCatalog(key) {
			width--
		}
	}
	return width
}

func (p schemaPosition) keptKeys(m map[string]any) []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(m)), p.isDefinitionCatalog)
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
	inlined, ok := inliner.resolve(body, atKeywords, 0)
	if !ok {
		return node
	}
	return inlined
}

func (r *schemaRefInliner) resolve(node any, at schemaPosition, depth int) (any, bool) {
	if at == atInstanceData {
		return node, true
	}
	switch v := node.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok && at == atKeywords {
			return r.resolveRef(v, ref, depth)
		}
		out := make(map[string]any, at.keptWidth(v))
		for _, key := range at.keptKeys(v) {
			resolved, ok := r.resolve(v[key], at.child(key), depth+1)
			if !ok {
				return nil, false
			}
			out[key] = resolved
		}
		return out, true
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			resolved, ok := r.resolve(child, at, depth+1)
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
	copied, ok := r.budget.copyWithin(target, atKeywords, depth)
	if !ok {
		return nil, false
	}
	r.visited[name] = struct{}{}
	defer delete(r.visited, name)
	return r.resolve(copied, atKeywords, depth)
}

func inlineGeminiSchemaRefs(v any, budget *schemaInlineBudget) (any, error) {
	root, ok := v.(map[string]any)
	if !ok {
		return v, nil
	}
	return newSchemaRefInliner(root, budget).resolveGemini(v, atKeywords, nil, 0)
}

type geminiDeclarationSchemas struct {
	budget schemaInlineBudget
	byName map[string]sanitizedGeminiSchema
}

type sanitizedGeminiSchema struct {
	input, output any
	err           error
}

func (s *geminiDeclarationSchemas) sanitizeOnce(name string, schema any) (any, error) {
	if prior, ok := s.byName[name]; ok && semanticJSONEqual(prior.input, schema) {
		return prior.output, prior.err
	}
	output, err := sanitizeSchemaForGemini(schema, &s.budget)
	if s.byName == nil {
		s.byName = make(map[string]sanitizedGeminiSchema)
	}
	s.byName[name] = sanitizedGeminiSchema{input: schema, output: output, err: err}
	return output, err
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

func (r *schemaRefInliner) resolveGemini(v any, at schemaPosition, path *schemaPath, depth int) (any, error) {
	if at == atInstanceData {
		return deepCopyJSON(v), nil
	}
	switch node := v.(type) {
	case map[string]any:
		if ref, ok := node["$ref"].(string); ok && at == atKeywords {
			return r.resolveGeminiRef(ref, path, depth)
		}
		out := make(map[string]any, at.keptWidth(node))
		for _, key := range at.keptKeys(node) {
			resolved, err := r.resolveGemini(node[key], at.child(key), path.child(key), depth+1)
			if err != nil {
				return nil, err
			}
			out[key] = resolved
		}
		return out, nil
	case []any:
		out := make([]any, len(node))
		for i, child := range node {
			resolved, err := r.resolveGemini(child, at, path.item(i), depth+1)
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
	copied, ok := r.budget.copyWithin(target, atKeywords, depth)
	if !ok {
		return nil, fmt.Errorf("%w at %s: inlining %q exceeds the schema inlining limits", ErrGeminiSchemaIncompatible, path.String(), ref)
	}
	r.visited[name] = struct{}{}
	defer delete(r.visited, name)
	return r.resolveGemini(copied, atKeywords, path, depth)
}
