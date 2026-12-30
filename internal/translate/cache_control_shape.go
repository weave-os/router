package translate

import (
	"weave-os/router/internal/jsonpath"
)

const maxCacheShapeDepth = 64

type cacheShapeReader struct{ jsonCursor }

func decodeAnthropicCacheShape(body []byte) (map[string]any, error) {
	start := skipJSONSpace(body, 0)
	if start == len(body) || body[start] != '{' || !jsonpath.ValidBytes(body) {
		return decodeJSONObjectWithNumbers(body)
	}
	reader := &cacheShapeReader{jsonCursor{json: body, pos: start}}
	shape := reader.members(func(key string) any {
		switch key {
		case "tools", "system":
			return reader.elements(reader.block)
		case "messages":
			return reader.elements(reader.message)
		default:
			return reader.raw()
		}
	})
	if reader.deepest > maxCacheShapeDepth {
		return decodeJSONObjectWithNumbers(body)
	}
	return shape, nil
}

func (r *cacheShapeReader) message() any {
	if r.json[r.pos] != '{' {
		return r.raw()
	}
	return r.members(func(key string) any {
		switch {
		case key == "role", key == "content" && r.json[r.pos] == '"':
			return r.scalar()
		case key == "content":
			return r.elements(r.block)
		default:
			return r.raw()
		}
	})
}

func (r *cacheShapeReader) block() any {
	if r.json[r.pos] != '{' {
		return r.raw()
	}
	return r.members(func(key string) any {
		switch key {
		case "type":
			return r.scalar()
		case "cache_control":
			return r.policy()
		default:
			return r.raw()
		}
	})
}

func (r *cacheShapeReader) policy() any {
	if r.json[r.pos] != '{' {
		return r.raw()
	}
	return r.members(func(string) any { return r.scalar() })
}

func (r *cacheShapeReader) members(decode func(key string) any) map[string]any {
	members := map[string]any{}
	r.object(func(key []byte) {
		name := decodeJSONString(key)
		members[name] = decode(name)
	})
	return members
}

func (r *cacheShapeReader) elements(decode func() any) any {
	if r.json[r.pos] != '[' {
		return r.raw()
	}
	elements := []any{}
	r.array(func() { elements = append(elements, decode()) })
	return elements
}

func (r *cacheShapeReader) scalar() any {
	switch raw := r.raw(); raw[0] {
	case '"':
		return decodeJSONString(raw)
	case 't':
		return true
	case 'f':
		return false
	default:
		return raw
	}
}
