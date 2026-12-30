package jsonpath

import (
	"strconv"
	"strings"
)

func Get(json, path string) Result {
	result, _ := find(json, path)
	return result
}

func GetBytes(json []byte, path string) Result {
	return detach(BorrowBytes(json, path))
}

func BorrowBytes(json []byte, path string) Result {
	if json == nil {
		return Result{}
	}
	return Get(readOnlyString(json), path)
}

func (r Result) Get(path string) Result {
	found, collected := find(r.Raw, path)
	if !collected {
		found.Index += r.Index
	}
	return found
}

type lookup struct {
	json      string
	value     Result
	collected bool
	pipe      string
	piped     bool
}

func find(json, path string) (result Result, collected bool) {
	search := lookup{json: json}
	if strings.HasPrefix(path, "..") {
		search.array(0, path[2:])
	} else if start := firstContainer(json); start >= 0 {
		search.descend(start, path)
	}
	if search.piped {
		value := search.value.Get(search.pipe)
		value.Index = 0
		return value, false
	}
	return search.value, search.collected
}

func (l *lookup) descend(open int, path string) (next int, found bool) {
	if l.json[open] == '{' {
		return l.object(open+1, path)
	}
	return l.array(open+1, path)
}

func (l *lookup) object(i int, path string) (next int, found bool) {
	step := splitObjectPath(path)
	json := l.json
	for i < len(json) {
		for i < len(json) && json[i] != '"' {
			if json[i] == '}' {
				return i + 1, false
			}
			i++
		}
		keyEnd := i
		if i < len(json) {
			keyEnd = stringEnd(json, i)
		}
		if keyEnd >= len(json) {
			return len(json), false
		}
		matched := keyMatches(json[i+1:keyEnd], step.key)
		i = nextToken(json, keyEnd+1)
		if i == len(json) {
			return i, false
		}
		if matched && step.more && tokenKinds[json[i]] == containerToken {
			if i, found = l.descend(i, step.rest); found {
				return i, true
			}
			continue
		}
		if matched && !step.more {
			return l.accept(i)
		}
		end, ok := tokenEnd(json, i)
		if !ok {
			return end, false
		}
		i = end
	}
	return i, false
}

func keyMatches(raw, key string) bool {
	if len(raw) <= len(key) {
		return raw == key && strings.IndexByte(raw, '\\') < 0
	}
	return strings.IndexByte(raw, '\\') >= 0 && unescape(raw) == key
}

func (l *lookup) array(i int, path string) (next int, found bool) {
	step := splitArrayPath(path)
	if step.piped {
		l.pipe, l.piped = step.pipe, true
	}
	json := l.json
	var starts []int
	for count := int64(0); i <= len(json); count++ {
		if step.collects {
			starts = append(starts, i)
		}
		i = nextElement(json, i)
		if i == len(json) || json[i] == ']' {
			if step.counts {
				l.countOrCollect(step, count, starts)
			}
			return i + 1, step.counts
		}
		selected := step.index == count
		if selected && step.more && tokenKinds[json[i]] == containerToken {
			if i, found = l.descend(i, step.rest); found {
				return i, true
			}
			continue
		}
		if selected && !step.more {
			return l.accept(i)
		}
		end, matched, ok := l.passElement(step, i)
		if matched || !ok {
			return end, matched
		}
		i = end
	}
	return i, false
}

func (l *lookup) passElement(step arrayStep, start int) (next int, matched, ok bool) {
	if step.query == nil {
		next, ok = tokenEnd(l.json, start)
		return next, false, ok
	}
	element, next, ok := readToken(l.json, start)
	return next, ok && l.acceptMatch(step, element), ok
}

func nextElement(json string, i int) int {
	for i < len(json) && json[i] != ']' && tokenKinds[json[i]] == noToken {
		i++
	}
	return i
}

func (l *lookup) accept(start int) (next int, found bool) {
	value, end, ok := readToken(l.json, start)
	if ok {
		l.value = value
	}
	return end, ok
}

func (l *lookup) acceptMatch(step arrayStep, element Result) bool {
	if !step.query.matches(element) {
		return false
	}
	l.value = element
	if step.more {
		l.value, _ = find(element.Raw, step.rest)
		if l.value.Index > 0 {
			l.value.Index += element.Index
		}
	}
	return true
}

func (l *lookup) countOrCollect(step arrayStep, count int64, starts []int) {
	if !step.collects {
		l.value = Result{Type: Number, Raw: strconv.FormatInt(count, 10), Num: float64(count)}
		return
	}
	collected := []byte{'['}
	for _, start := range starts {
		if start = skipSpace(l.json, start); start >= len(l.json) || l.json[start] == ']' {
			continue
		}
		element, _, ok := parseElement(l.json, start)
		if !ok {
			continue
		}
		if member := element.Get(step.collectPath); member.Exists() {
			if len(collected) > 1 {
				collected = append(collected, ',')
			}
			collected = append(collected, member.Raw...)
		}
	}
	collected = append(collected, ']')
	l.value, l.collected = Result{Type: JSON, Raw: readOnlyString(collected)}, true
}

func parseElement(json string, i int) (element Result, next int, ok bool) {
	i = nextToken(json, i)
	if i == len(json) {
		return Result{}, i, false
	}
	return readToken(json, i)
}
