package translate

import (
	"weave-os/router/internal/jsonpath"
)

type rawJSON []byte

type cacheShapeReader struct {
	body []byte
	pos  int
}

func decodeAnthropicCacheShape(body []byte) (map[string]any, error) {
	start := skipJSONSpace(body, 0)
	if start == len(body) || body[start] != '{' || !jsonpath.ValidBytes(body) {
		return decodeJSONObjectWithNumbers(body)
	}
	reader := &cacheShapeReader{body: body, pos: start}
	return reader.object(func(key string) any {
		switch key {
		case "tools", "system":
			return reader.array(reader.block)
		case "messages":
			return reader.array(reader.message)
		default:
			return reader.raw()
		}
	}), nil
}

func (r *cacheShapeReader) message() any {
	if r.body[r.pos] != '{' {
		return r.raw()
	}
	return r.object(func(key string) any {
		switch {
		case key == "role", key == "content" && r.body[r.pos] == '"':
			return r.scalar()
		case key == "content":
			return r.array(r.block)
		default:
			return r.raw()
		}
	})
}

func (r *cacheShapeReader) block() any {
	if r.body[r.pos] != '{' {
		return r.raw()
	}
	return r.object(func(key string) any {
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
	if r.body[r.pos] != '{' {
		return r.raw()
	}
	return r.object(func(string) any { return r.scalar() })
}

func (r *cacheShapeReader) object(member func(key string) any) map[string]any {
	members := map[string]any{}
	r.pos = skipJSONSpace(r.body, r.pos+1)
	for r.body[r.pos] != '}' {
		if r.body[r.pos] == ',' {
			r.pos = skipJSONSpace(r.body, r.pos+1)
		}
		keyStart := r.pos
		r.pos, _ = skipJSONString(r.body, keyStart)
		key := decodeJSONString(r.body[keyStart:r.pos])
		r.pos = skipJSONSpace(r.body, skipJSONSpace(r.body, r.pos)+1)
		members[key] = member(key)
		r.pos = skipJSONSpace(r.body, r.pos)
	}
	r.pos++
	return members
}

func (r *cacheShapeReader) array(element func() any) any {
	if r.body[r.pos] != '[' {
		return r.raw()
	}
	elements := []any{}
	r.pos = skipJSONSpace(r.body, r.pos+1)
	for r.body[r.pos] != ']' {
		if r.body[r.pos] == ',' {
			r.pos = skipJSONSpace(r.body, r.pos+1)
		}
		elements = append(elements, element())
		r.pos = skipJSONSpace(r.body, r.pos)
	}
	r.pos++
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

func (r *cacheShapeReader) raw() rawJSON {
	start := r.pos
	r.pos, _ = skipJSONValue(r.body, start)
	return r.body[start:r.pos:r.pos]
}
