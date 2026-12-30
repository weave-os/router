package jsonpath

import "strings"

type objectStep struct {
	key  string
	rest string
	more bool
}

func splitObjectPath(path string) objectStep {
	i := 0
	for i < len(path) && path[i] != '.' && path[i] != '\\' {
		i++
	}
	if i == len(path) {
		return objectStep{key: path}
	}
	if path[i] == '.' {
		return objectStep{key: path[:i], rest: path[i+1:], more: true}
	}
	key := []byte(path[:i])
	for ; i < len(path); i++ {
		switch path[i] {
		case '\\':
			i++
			if i < len(path) {
				key = append(key, path[i])
			}
		case '.':
			return objectStep{key: string(key), rest: path[i+1:], more: true}
		default:
			key = append(key, path[i])
		}
	}
	return objectStep{key: string(key)}
}

type arrayStep struct {
	index       int64
	counts      bool
	collects    bool
	collectPath string
	query       *arrayQuery
	rest        string
	more        bool
	pipe        string
	piped       bool
}

func splitArrayPath(path string) arrayStep {
	step := arrayStep{index: -1}
	i := 0
	if strings.HasPrefix(path, "#(") || strings.HasPrefix(path, "#[") {
		query, end, ok := parseArrayQuery(path)
		step.query = &query
		if !ok {
			return step
		}
		i = end
	}
	for i < len(path) && path[i] != '.' && path[i] != '|' {
		i++
	}
	part := path[:i]
	step.counts = part == "#"
	if index, ok := wrappingUint(part); ok {
		step.index = int64(index)
	}
	if i == len(path) {
		return step
	}
	rest := path[i+1:]
	if path[i] == '|' {
		step.pipe, step.piped = rest, true
		return step
	}
	step.rest, step.more = rest, true
	if step.counts {
		step.collects, step.collectPath = true, rest
	}
	return step
}

type arrayQuery struct {
	path  string
	op    string
	value string
}

func parseArrayQuery(text string) (query arrayQuery, end int, ok bool) {
	depth, comparison, escaped := 1, 0, false
	i := 2
	for ; i < len(text); i++ {
		if depth == 1 && comparison == 0 && (text[i] == '!' || text[i] == '=') {
			comparison = i
			continue
		}
		switch text[i] {
		case '\\':
			i++
		case '[', '(':
			depth++
		case ']', ')':
			depth--
		case '"':
			var hasEscape bool
			i, hasEscape = quotedEnd(text, i)
			escaped = escaped || hasEscape
		}
		if depth == 0 {
			break
		}
	}
	if depth > 0 {
		return arrayQuery{}, 0, false
	}
	if comparison == 0 {
		return arrayQuery{path: trimSpace(text[2:i])}, i + 1, true
	}
	query.path = trimSpace(text[2:comparison])
	query.op, query.value = splitComparison(trimSpace(text[comparison:i]))
	if len(query.value) >= 2 && query.value[0] == '"' && query.value[len(query.value)-1] == '"' {
		query.value = query.value[1 : len(query.value)-1]
		if escaped {
			query.value = unescape(query.value)
		}
	}
	return query, i + 1, true
}

func quotedEnd(text string, open int) (end int, escaped bool) {
	for i := open + 1; i < len(text); i++ {
		switch text[i] {
		case '\\':
			escaped = true
			i++
		case '"':
			return i, escaped
		}
	}
	return len(text), escaped
}

func splitComparison(text string) (op, value string) {
	switch {
	case strings.HasPrefix(text, "!="):
		op, value = "!=", text[2:]
	case strings.HasPrefix(text, "=="):
		op, value = "=", text[2:]
	case strings.HasPrefix(text, "="):
		op, value = "=", text[1:]
	default:
		return "", text
	}
	return op, trimSpace(value)
}

func trimSpace(text string) string {
	return strings.TrimFunc(text, func(r rune) bool { return r <= ' ' })
}

func (q *arrayQuery) matches(element Result) bool {
	value := element
	if element.Type == JSON {
		value = element.Get(q.path)
	} else if q.path != "" {
		return false
	}
	if !value.Exists() || q.op == "" {
		return value.Exists()
	}
	equal, comparable := q.equals(value)
	return comparable && equal == (q.op == "=")
}

func (q *arrayQuery) equals(value Result) (equal, comparable bool) {
	switch value.Type {
	case String:
		return value.Str == q.value, true
	case Number:
		return value.Num == numberResult(q.value, 0).Num, true
	case True:
		return q.value == "true", true
	case False:
		return q.value == "false", true
	default:
		return false, false
	}
}

var pathEscapes = func() (needsEscape [256]bool) {
	for c := '!'; c <= '~'; c++ {
		safe := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == ':'
		needsEscape[c] = !safe
	}
	return needsEscape
}()

func Escape(key string) string {
	var out strings.Builder
	for i := range len(key) {
		if pathEscapes[key[i]] {
			out.WriteByte('\\')
		}
		out.WriteByte(key[i])
	}
	return out.String()
}
