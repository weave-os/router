package translate

import (
	"bytes"
	"unicode/utf8"

	"weave-os/router/internal/jsonpath"
)

const maxDecodedJSONDepth = 10_000

var (
	boxedTokenEmpty            any = ""
	boxedTokenText             any = "text"
	boxedTokenUser             any = "user"
	boxedTokenAssistant        any = "assistant"
	boxedTokenSystem           any = "system"
	boxedTokenToolUse          any = "tool_use"
	boxedTokenToolResult       any = "tool_result"
	boxedTokenThinking         any = "thinking"
	boxedTokenRedactedThinking any = "redacted_thinking"
	boxedTokenEphemeral        any = "ephemeral"
	boxedToken5m               any = "5m"
	boxedToken1h               any = "1h"
)

type cacheShapeReader struct{ jsonCursor }

func decodeAnthropicCacheShape(body []byte) (map[string]any, error) {
	start := skipJSONSpace(body, 0)
	if start == len(body) || body[start] != '{' {
		return decodeJSONObjectWithNumbers(body)
	}
	valid, bracketTooDeep := jsonpath.ValidBytesWithin(body, maxDecodedJSONDepth)
	if bracketTooDeep != 0 {
		return decodeJSONObjectWithNumbers(append(bytes.Repeat([]byte{'['}, maxDecodedJSONDepth), bracketTooDeep))
	}
	if !valid {
		return decodeJSONObjectWithNumbers(body)
	}
	reader := cacheShapeReader{jsonCursor{json: body, pos: start}}
	return reader.root(), nil
}

func (r *cacheShapeReader) nextKey() string {
	keyStart := r.pos
	keyEnd, _ := skipJSONString(r.json, keyStart)
	r.pos = skipJSONSpace(r.json, skipJSONSpace(r.json, keyEnd)+1)
	return decodeJSONString(r.json[keyStart:keyEnd])
}

func (r *cacheShapeReader) root() map[string]any {
	members := make(map[string]any, 6)
	r.container++
	r.pos = skipJSONSpace(r.json, r.pos+1)
	for r.json[r.pos] != '}' {
		if r.json[r.pos] == ',' {
			r.pos = skipJSONSpace(r.json, r.pos+1)
		}
		key := r.nextKey()
		switch key {
		case "tools", "system":
			members[key] = r.elements(2, (*cacheShapeReader).block)
		case "messages":
			members[key] = r.elements(8, (*cacheShapeReader).message)
		default:
			members[key] = r.raw()
		}
		r.pos = skipJSONSpace(r.json, r.pos)
	}
	r.pos++
	return members
}

func (r *cacheShapeReader) message() any {
	if r.json[r.pos] != '{' {
		return r.raw()
	}
	members := make(map[string]any, 2)
	r.container++
	r.pos = skipJSONSpace(r.json, r.pos+1)
	for r.json[r.pos] != '}' {
		if r.json[r.pos] == ',' {
			r.pos = skipJSONSpace(r.json, r.pos+1)
		}
		key := r.nextKey()
		switch {
		case key == "role", key == "content" && r.json[r.pos] == '"':
			members[key] = r.scalar()
		case key == "content":
			members[key] = r.elements(2, (*cacheShapeReader).block)
		default:
			members[key] = r.raw()
		}
		r.pos = skipJSONSpace(r.json, r.pos)
	}
	r.pos++
	return members
}

func (r *cacheShapeReader) block() any {
	if r.json[r.pos] != '{' {
		return r.raw()
	}
	members := make(map[string]any, 4)
	r.container++
	r.pos = skipJSONSpace(r.json, r.pos+1)
	for r.json[r.pos] != '}' {
		if r.json[r.pos] == ',' {
			r.pos = skipJSONSpace(r.json, r.pos+1)
		}
		key := r.nextKey()
		switch key {
		case "type":
			members[key] = r.scalar()
		case "cache_control":
			members[key] = r.policy()
		default:
			members[key] = r.raw()
		}
		r.pos = skipJSONSpace(r.json, r.pos)
	}
	r.pos++
	return members
}

func (r *cacheShapeReader) policy() any {
	if r.json[r.pos] != '{' {
		return r.raw()
	}
	members := make(map[string]any, 2)
	r.container++
	r.pos = skipJSONSpace(r.json, r.pos+1)
	for r.json[r.pos] != '}' {
		if r.json[r.pos] == ',' {
			r.pos = skipJSONSpace(r.json, r.pos+1)
		}
		key := r.nextKey()
		members[key] = r.scalar()
		r.pos = skipJSONSpace(r.json, r.pos)
	}
	r.pos++
	return members
}

func (r *cacheShapeReader) elements(capacity int, decode func(*cacheShapeReader) any) any {
	if r.json[r.pos] != '[' {
		return r.raw()
	}
	elements := make([]any, 0, capacity)
	r.container++
	r.pos = skipJSONSpace(r.json, r.pos+1)
	for r.json[r.pos] != ']' {
		if r.json[r.pos] == ',' {
			r.pos = skipJSONSpace(r.json, r.pos+1)
		}
		elements = append(elements, decode(r))
		r.pos = skipJSONSpace(r.json, r.pos)
	}
	r.pos++
	return elements
}

func internBoxedJSONToken(inner []byte) (any, bool) {
	switch string(inner) {
	case "":
		return boxedTokenEmpty, true
	case "text":
		return boxedTokenText, true
	case "user":
		return boxedTokenUser, true
	case "assistant":
		return boxedTokenAssistant, true
	case "system":
		return boxedTokenSystem, true
	case "tool_use":
		return boxedTokenToolUse, true
	case "tool_result":
		return boxedTokenToolResult, true
	case "thinking":
		return boxedTokenThinking, true
	case "redacted_thinking":
		return boxedTokenRedactedThinking, true
	case "ephemeral":
		return boxedTokenEphemeral, true
	case "5m":
		return boxedToken5m, true
	case "1h":
		return boxedToken1h, true
	default:
		return nil, false
	}
}

func (r *cacheShapeReader) scalar() any {
	switch raw := r.raw(); raw[0] {
	case '"':
		if bytes.IndexByte(raw, '\\') < 0 && utf8.Valid(raw) {
			if boxed, ok := internBoxedJSONToken(raw[1 : len(raw)-1]); ok {
				return boxed
			}
		}
		return decodeJSONString(raw)
	case 't':
		return true
	case 'f':
		return false
	default:
		return raw
	}
}
